package id_verify_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/config"
	"syn/internal/discord/cache"
	"syn/internal/discord/handlers/common"
	"syn/internal/discord/handlers/id_verify"
	"syn/internal/discord/handlers/verify"
	"syn/internal/discord/syncutil"
	"syn/internal/domain"
	"syn/internal/service"
)

type mockIDVerifyRepoHandler struct {
	mu       sync.Mutex
	requests map[string]*domain.IDVerificationRequest
}

func newMockIDVerifyRepoHandler() *mockIDVerifyRepoHandler {
	return &mockIDVerifyRepoHandler{
		requests: make(map[string]*domain.IDVerificationRequest),
	}
}

func (m *mockIDVerifyRepoHandler) CreateRequest(_ context.Context, req *domain.IDVerificationRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	req.ID = "id-req-" + req.ChannelID
	m.requests[req.ID] = req
	return nil
}

func (m *mockIDVerifyRepoHandler) GetRequestByChannelID(_ context.Context, guildID, channelID string) (*domain.IDVerificationRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.requests {
		if r.GuildID == guildID && r.ChannelID == channelID {
			return r, nil
		}
	}
	return nil, domain.ErrIDVerifyRequestNotFound
}

func (m *mockIDVerifyRepoHandler) GetPendingRequestByUser(_ context.Context, guildID, userID string) (*domain.IDVerificationRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.requests {
		if r.GuildID == guildID && r.UserID == userID && r.Status == domain.IDVerificationStatusPending {
			return r, nil
		}
	}
	return nil, nil
}

func (m *mockIDVerifyRepoHandler) UpdateRequestStatus(
	_ context.Context,
	id string,
	status domain.IDVerificationStatus,
	reviewerID, reason string,
	reviewedAt time.Time,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.requests[id]
	if !ok {
		return domain.ErrIDVerifyRequestNotFound
	}
	r.Status = status
	r.ReviewedByID = reviewerID
	r.ReviewReason = reason
	r.ReviewedAt = &reviewedAt
	return nil
}

type mockVerifyRepoStateful struct {
	mu      sync.Mutex
	records map[string]*domain.Verification
}

func newMockVerifyRepoStateful() *mockVerifyRepoStateful {
	return &mockVerifyRepoStateful{
		records: make(map[string]*domain.Verification),
	}
}

func (m *mockVerifyRepoStateful) GetByUserID(_ context.Context, guildID, userID string) (*domain.Verification, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.records[guildID+":"+userID], nil
}

func (m *mockVerifyRepoStateful) SaveVerification(_ context.Context, v *domain.Verification) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.records[v.GuildID+":"+v.DiscordUserID] = v
	return nil
}

func TestIDVerifyCommandDefinition(t *testing.T) {
	t.Parallel()

	cmd := id_verify.IDVerifyCommandDefinition()
	if cmd.Name != "id-verify" {
		t.Fatalf("expected command name 'id-verify', got %s", cmd.Name)
	}
	if cmd.DefaultMemberPermissions != nil {
		t.Fatal("expected DefaultMemberPermissions to be nil so ID Reviewers, Helpers, and Staff can invoke /id-verify without Administrator bit")
	}
	if cmd.DMPermission == nil || *cmd.DMPermission != false {
		t.Fatal("expected DMPermission to be false")
	}

	expectedSubs := map[string]bool{
		"panel":   false,
		"approve": false,
		"deny":    false,
		"revoke":  false,
		"status":  false,
	}
	for _, opt := range cmd.Options {
		if _, ok := expectedSubs[opt.Name]; ok {
			expectedSubs[opt.Name] = true
		}
	}
	for name, found := range expectedSubs {
		if !found {
			t.Errorf("expected subcommand %q in /id-verify", name)
		}
	}
}

func TestBuildIDVerifyPanel(t *testing.T) {
	t.Parallel()

	embed := id_verify.BuildIDVerifyPanelEmbed()
	if embed == nil || embed.Title == "" {
		t.Fatal("expected non-empty ID verify panel embed")
	}

	buttons := id_verify.BuildIDVerifyPanelButtons()
	if len(buttons) != 1 {
		t.Fatalf("expected 1 action row for ID verify panel, got %d", len(buttons))
	}
}

func TestIDVerifyHandler_FullFlowAndStaffGate(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	idRepo := newMockIDVerifyRepoHandler()
	vRepo := newMockVerifyRepoStateful()
	cfg := &config.Config{
		GuildID:             "guild_1",
		VerifiedRoleID:      "role_verified",
		IDVerifiedRoleID:    "role_id_verified",
		UnverifiedRoleID:    "role_unverified",
		StaffRoleIDs:        []string{"role_staff"},
		ServerHelperRoleIDs: []string{"role_helper"},
		IDCheckerRoleIDs:    []string{"role_id_reviewer"},
	}
	lockMgr := syncutil.NewUserLockManager()
	svc := service.NewIDVerificationService(idRepo, vRepo, nil, cfg.StaffRoleIDs, logger)
	h := id_verify.NewIDVerifyHandler(svc, cfg, nil, lockMgr, logger)

	var roleMu sync.Mutex
	grantedRoles := make(map[string]bool)
	session, _ := discordgo.New("Bot test_token")
	session.StateEnabled = true
	session.State.User = &discordgo.User{ID: "bot_id"}
	session.Client = &http.Client{
		Transport: common.MockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodPut && strings.Contains(req.URL.Path, "/members/applicant_1/roles/") {
				parts := strings.Split(req.URL.Path, "/roles/")
				if len(parts) == 2 {
					roleMu.Lock()
					grantedRoles[parts[1]] = true
					roleMu.Unlock()
				}
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"id": "ch_id_verify_100"}`)),
			}, nil
		}),
	}

	// 1. Non-staff member attempting to invoke /id-verify panel is blocked
	unauthCmd := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:      "int_unauth",
			GuildID: "guild_1",
			Type:    discordgo.InteractionApplicationCommand,
			Member: &discordgo.Member{
				User:  &discordgo.User{ID: "regular_user"},
				Roles: []string{"role_regular"},
			},
			Data: discordgo.ApplicationCommandInteractionData{
				Name: "id-verify",
				Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{
						Name: "panel",
						Type: discordgo.ApplicationCommandOptionSubCommand,
					},
				},
			},
		},
	}
	h.HandleIDVerifyCommand(session, unauthCmd)

	// 2. Staff attempting to run /id-verify outside an ID verification ticket channel (e.g. ch_general) is blocked
	outsideTicketCmd := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:        "int_outside_ticket",
			GuildID:   "guild_1",
			ChannelID: "ch_general",
			Type:      discordgo.InteractionApplicationCommand,
			Member: &discordgo.Member{
				User:  &discordgo.User{ID: "staff_user"},
				Roles: []string{"role_staff"},
			},
			Data: discordgo.ApplicationCommandInteractionData{
				Name: "id-verify",
				Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{
						Name: "approve",
						Type: discordgo.ApplicationCommandOptionSubCommand,
						Options: []*discordgo.ApplicationCommandInteractionDataOption{
							{
								Name:  "member",
								Type:  discordgo.ApplicationCommandOptionUser,
								Value: "applicant_1",
							},
						},
					},
				},
			},
		},
	}
	h.HandleIDVerifyCommand(session, outsideTicketCmd)
	if verOutside, _ := vRepo.GetByUserID(context.Background(), "guild_1", "applicant_1"); verOutside != nil && verOutside.IsVerified {
		t.Fatal("expected /id-verify approve outside an ID verification ticket channel to be rejected")
	}

	// 3. Regular user clicks "btn_id_verify_start" to open their private ID verification channel
	startClick := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:      "int_start",
			GuildID: "guild_1",
			Type:    discordgo.InteractionMessageComponent,
			Member: &discordgo.Member{
				User:  &discordgo.User{ID: "applicant_1", Username: "applicant"},
				Roles: []string{"role_unverified"},
			},
			Data: discordgo.MessageComponentInteractionData{
				CustomID: "btn_id_verify_start",
			},
		},
	}
	if !h.HandleComponentInteraction(session, startClick) {
		t.Fatal("expected HandleComponentInteraction to handle btn_id_verify_start")
	}

	req, err := idRepo.GetPendingRequestByUser(context.Background(), "guild_1", "applicant_1")
	if err != nil || req == nil {
		t.Fatalf("expected pending ID verification request for applicant_1, got req=%v err=%v", req, err)
	}

	// 4. Non-staff user tries to click "btn_id_verify_approve:applicant_1" -> blocked!
	unauthApproveClick := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:        "int_unauth_btn",
			GuildID:   "guild_1",
			ChannelID: "ch_id_verify_100",
			Type:      discordgo.InteractionMessageComponent,
			Member: &discordgo.Member{
				User:  &discordgo.User{ID: "applicant_1"},
				Roles: []string{"role_unverified"},
			},
			Data: discordgo.MessageComponentInteractionData{
				CustomID: "btn_id_verify_approve:applicant_1",
			},
		},
	}
	h.HandleComponentInteraction(session, unauthApproveClick)

	verBefore, _ := vRepo.GetByUserID(context.Background(), "guild_1", "applicant_1")
	if verBefore != nil && verBefore.IsVerified {
		t.Fatal("expected applicant_1 to NOT be verified when non-staff clicks approve")
	}

	// 5. ID Reviewer (role_id_reviewer) runs /id-verify approve inside the channel
	approveCmd := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:        "int_approve",
			GuildID:   "guild_1",
			ChannelID: "ch_id_verify_100",
			Type:      discordgo.InteractionApplicationCommand,
			Member: &discordgo.Member{
				User:  &discordgo.User{ID: "reviewer_user"},
				Roles: []string{"role_id_reviewer"},
			},
			Data: discordgo.ApplicationCommandInteractionData{
				Name: "id-verify",
				Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{
						Name: "approve",
						Type: discordgo.ApplicationCommandOptionSubCommand,
						Options: []*discordgo.ApplicationCommandInteractionDataOption{
							{
								Name:  "notes",
								Type:  discordgo.ApplicationCommandOptionString,
								Value: "DOB verified",
							},
						},
					},
				},
			},
		},
	}
	h.HandleIDVerifyCommand(session, approveCmd)

	verAfter, _ := vRepo.GetByUserID(context.Background(), "guild_1", "applicant_1")
	if verAfter == nil || !verAfter.IsVerified {
		t.Fatal("expected applicant_1 to be verified after staff approval")
	}

	roleMu.Lock()
	gotVerified := grantedRoles["role_verified"]
	gotIDVerified := grantedRoles["role_id_verified"]
	roleMu.Unlock()
	if !gotVerified || !gotIDVerified {
		t.Fatalf("expected both role_verified (%v) and role_id_verified (%v) to be granted upon ID verification approval", gotVerified, gotIDVerified)
	}

	// 6. Staff runs /id-verify status for applicant_1 inside the ID verification ticket channel
	statusCmd := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:        "int_status",
			GuildID:   "guild_1",
			ChannelID: "ch_id_verify_100",
			Type:      discordgo.InteractionApplicationCommand,
			Member: &discordgo.Member{
				User:  &discordgo.User{ID: "staff_user"},
				Roles: []string{"role_staff"},
			},
			Data: discordgo.ApplicationCommandInteractionData{
				Name: "id-verify",
				Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{
						Name: "status",
						Type: discordgo.ApplicationCommandOptionSubCommand,
						Options: []*discordgo.ApplicationCommandInteractionDataOption{
							{
								Name:  "member",
								Type:  discordgo.ApplicationCommandOptionUser,
								Value: "applicant_1",
							},
						},
					},
				},
			},
		},
	}
	h.HandleIDVerifyCommand(session, statusCmd)

	// 7. Staff runs /id-verify revoke for applicant_1 inside the ID verification ticket channel
	revokeCmd := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:        "int_revoke",
			GuildID:   "guild_1",
			ChannelID: "ch_id_verify_100",
			Type:      discordgo.InteractionApplicationCommand,
			Member: &discordgo.Member{
				User:  &discordgo.User{ID: "staff_user"},
				Roles: []string{"role_staff"},
			},
			Data: discordgo.ApplicationCommandInteractionData{
				Name: "id-verify",
				Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{
						Name: "revoke",
						Type: discordgo.ApplicationCommandOptionSubCommand,
						Options: []*discordgo.ApplicationCommandInteractionDataOption{
							{
								Name:  "member",
								Type:  discordgo.ApplicationCommandOptionUser,
								Value: "applicant_1",
							},
							{
								Name:  "reason",
								Type:  discordgo.ApplicationCommandOptionString,
								Value: "Policy violation",
							},
						},
					},
				},
			},
		},
	}
	h.HandleIDVerifyCommand(session, revokeCmd)

	verRevoked, _ := vRepo.GetByUserID(context.Background(), "guild_1", "applicant_1")
	if verRevoked == nil || verRevoked.IsVerified {
		t.Fatal("expected applicant_1 verification to be revoked")
	}

	// 8. Member who is already verified (holding Verified and/or IDVerified roles) IS allowed to open a verification ticket
	alreadyIDVerifiedClick := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:      "int_already_idv",
			GuildID: "guild_1",
			Type:    discordgo.InteractionMessageComponent,
			Member: &discordgo.Member{
				User:  &discordgo.User{ID: "applicant_idv", Username: "alreadyidv"},
				Roles: []string{"role_verified", "role_id_verified"},
			},
			Data: discordgo.MessageComponentInteractionData{
				CustomID: "btn_id_verify_start",
			},
		},
	}
	h.HandleComponentInteraction(session, alreadyIDVerifiedClick)
	if newReq, _ := idRepo.GetPendingRequestByUser(context.Background(), "guild_1", "applicant_idv"); newReq == nil {
		t.Fatal("expected already-verified member to be allowed to open a verification ticket, got nil")
	}
}

func TestIDVerifyHandler_ApproveButtonRunsVerifyMemberAndPostsGeneralWelcome(t *testing.T) {
	t.Parallel()

	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	idRepo := newMockIDVerifyRepoHandler()
	vRepo := newMockVerifyRepoStateful()

	cfg := &config.Config{
		GuildID:             "guild_1",
		IDVerifiedRoleID:    "role_id_verified",
		UnverifiedRoleID:    "role_unverified",
		StaffRoleIDs:        []string{"role_staff"},
		ServerHelperRoleIDs: []string{"role_helper"},
	}

	resCache := cache.NewResourceCache(silentLogger)
	resCache.SetChannel("ch_general", "general")
	resCache.SetChannel("ch_more_kink_roles", "more-kink-roles")
	resCache.SetChannel("ch_about_me", "about-me")

	verifySvc := service.NewVerificationService(vRepo, nil, cfg.IDVerifyReviewerRoleIDs(), silentLogger)
	verifyHandler := verify.NewVerifyHandler(verifySvc, cfg.IDVerifiedRoleID, cfg.UnverifiedRoleID, nil, silentLogger)
	verifyHandler.SetWelcomeConfig(resCache, "")

	idVerifySvc := service.NewIDVerificationService(idRepo, vRepo, nil, cfg.IDVerifyReviewerRoleIDs(), silentLogger)
	h := id_verify.NewIDVerifyHandler(idVerifySvc, cfg, resCache, syncutil.NewUserLockManager(), silentLogger)
	h.SetVerifyHandler(verifyHandler)

	_, _ = idVerifySvc.CreateRequest(context.Background(), "guild_1", "ch_id_verify_btn", "applicant_btn")

	var mu sync.Mutex
	grantedRoles := make(map[string]bool)
	removedRoles := make(map[string]bool)
	var generalWelcomePosted string

	s, _ := discordgo.New("Bot mock-token")
	s.Client.Transport = common.MockRoundTripper(func(req *http.Request) (*http.Response, error) {
		path := req.URL.Path
		if req.Method == http.MethodPut && strings.Contains(path, "/members/applicant_btn/roles/") {
			parts := strings.Split(path, "/roles/")
			if len(parts) == 2 {
				mu.Lock()
				grantedRoles[parts[1]] = true
				mu.Unlock()
			}
		}
		if req.Method == http.MethodDelete && strings.Contains(path, "/members/applicant_btn/roles/") {
			parts := strings.Split(path, "/roles/")
			if len(parts) == 2 {
				mu.Lock()
				removedRoles[parts[1]] = true
				mu.Unlock()
			}
		}
		if req.Method == http.MethodPost && strings.Contains(path, "/channels/ch_general/messages") {
			b, _ := io.ReadAll(req.Body)
			mu.Lock()
			generalWelcomePosted = string(b)
			mu.Unlock()
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"id":"msg_ok"}`)),
			Header:     make(http.Header),
		}, nil
	})

	approveBtnClick := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:        "int_btn_approve",
			GuildID:   "guild_1",
			ChannelID: "ch_id_verify_btn",
			Type:      discordgo.InteractionMessageComponent,
			Member: &discordgo.Member{
				User:  &discordgo.User{ID: "helper_1"},
				Roles: []string{"role_helper"},
			},
			Data: discordgo.MessageComponentInteractionData{
				CustomID: "btn_id_verify_approve:applicant_btn",
			},
		},
	}

	if !h.HandleComponentInteraction(s, approveBtnClick) {
		t.Fatal("expected btn_id_verify_approve to be handled")
	}

	mu.Lock()
	defer mu.Unlock()
	if !removedRoles["role_unverified"] {
		t.Error("expected role_unverified to be removed via verify-member workflow")
	}
	if !grantedRoles["role_id_verified"] {
		t.Error("expected role_id_verified to be granted via verify-member workflow")
	}
	if generalWelcomePosted == "" {
		t.Fatal("expected welcome message to be posted in #general when Approve button is pressed")
	}
	if !strings.Contains(generalWelcomePosted, "ch_more_kink_roles") || !strings.Contains(generalWelcomePosted, "ch_about_me") {
		t.Errorf("expected welcome message in #general to reference ch_more_kink_roles and ch_about_me, got %s", generalWelcomePosted)
	}
}

func TestIDVerifyHandler_ApproveButtonDoubleClickDoesNotDoublePostGeneralWelcome(t *testing.T) {
	t.Parallel()

	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	idRepo := newMockIDVerifyRepoHandler()
	vRepo := newMockVerifyRepoStateful()

	cfg := &config.Config{
		GuildID:             "guild_dup",
		IDVerifiedRoleID:    "role_id_verified",
		UnverifiedRoleID:    "role_unverified",
		StaffRoleIDs:        []string{"role_staff"},
		ServerHelperRoleIDs: []string{"role_helper"},
	}

	resCache := cache.NewResourceCache(silentLogger)
	resCache.SetChannel("ch_general", "general")
	resCache.SetChannel("ch_more_kink_roles", "more-kink-roles")
	resCache.SetChannel("ch_about_me", "about-me")

	verifySvc := service.NewVerificationService(vRepo, nil, cfg.IDVerifyReviewerRoleIDs(), silentLogger)
	verifyHandler := verify.NewVerifyHandler(verifySvc, cfg.IDVerifiedRoleID, cfg.UnverifiedRoleID, nil, silentLogger)
	verifyHandler.SetWelcomeConfig(resCache, "")

	idVerifySvc := service.NewIDVerificationService(idRepo, vRepo, nil, cfg.IDVerifyReviewerRoleIDs(), silentLogger)
	h := id_verify.NewIDVerifyHandler(idVerifySvc, cfg, resCache, syncutil.NewUserLockManager(), silentLogger)
	h.SetVerifyHandler(verifyHandler)

	_, _ = idVerifySvc.CreateRequest(context.Background(), "guild_dup", "ch_id_verify_dup", "applicant_dup")

	var mu sync.Mutex
	var generalWelcomeCount int
	var ticketConfirmCount int
	var deferAckCount int
	var panelButtonEdits int
	var firstAction string

	s, _ := discordgo.New("Bot mock-token")
	s.Client.Transport = common.MockRoundTripper(func(req *http.Request) (*http.Response, error) {
		path := req.URL.Path
		bodyBytes, _ := io.ReadAll(req.Body)
		bodyStr := string(bodyBytes)

		mu.Lock()
		switch {
		case req.Method == http.MethodPost && strings.Contains(path, "/interactions/") && strings.HasSuffix(path, "/callback"):
			if strings.Contains(bodyStr, `"type":5`) {
				deferAckCount++
				if firstAction == "" {
					firstAction = "defer"
				}
			}
		case req.Method == http.MethodPost && strings.Contains(path, "/channels/ch_general/messages"):
			generalWelcomeCount++
			if firstAction == "" {
				firstAction = "general_welcome"
			}
		case req.Method == http.MethodPost && strings.Contains(path, "/channels/ch_id_verify_dup/messages"):
			ticketConfirmCount++
		case req.Method == http.MethodPatch && strings.Contains(path, "/channels/ch_id_verify_dup/messages/msg_panel_dup"):
			panelButtonEdits++
		}
		mu.Unlock()

		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"id":"msg_ok"}`)),
			Header:     make(http.Header),
		}, nil
	})

	makeApproveClick := func(intID string) *discordgo.InteractionCreate {
		return &discordgo.InteractionCreate{
			Interaction: &discordgo.Interaction{
				ID:        intID,
				Token:     "tok_" + intID,
				GuildID:   "guild_dup",
				ChannelID: "ch_id_verify_dup",
				Type:      discordgo.InteractionMessageComponent,
				Message:   &discordgo.Message{ID: "msg_panel_dup"},
				Member: &discordgo.Member{
					User:  &discordgo.User{ID: "helper_1"},
					Roles: []string{"role_helper"},
				},
				Data: discordgo.MessageComponentInteractionData{
					CustomID: "btn_id_verify_approve:applicant_dup",
				},
			},
		}
	}

	// Simulate clicking Approve twice (e.g. reviewer double-clicks or clicks again)
	h.HandleComponentInteraction(s, makeApproveClick("int_click_1"))
	h.HandleComponentInteraction(s, makeApproveClick("int_click_2"))

	mu.Lock()
	defer mu.Unlock()
	if firstAction != "defer" {
		t.Errorf("expected interaction to be deferred BEFORE sending roles/welcome messages, first action was %q", firstAction)
	}
	if deferAckCount != 2 {
		t.Errorf("expected both clicks to receive immediate deferred ACKs, got %d", deferAckCount)
	}
	if generalWelcomeCount != 1 {
		t.Fatalf("expected #general welcome message to be posted EXACTLY ONCE on double-click, got %d", generalWelcomeCount)
	}
	if ticketConfirmCount != 1 {
		t.Errorf("expected approval confirmation embed in ticket channel once, got %d", ticketConfirmCount)
	}
	if panelButtonEdits != 1 {
		t.Errorf("expected ticket panel buttons to be disabled once, got %d edits", panelButtonEdits)
	}
}

