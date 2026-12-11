package points_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/config"
	"syn/internal/discord/handlers/common"
	"syn/internal/discord/handlers/points"
	"syn/internal/domain"
	"syn/internal/service"
	"sync"
)

type mockPointsRepo struct {
	mu      sync.Mutex
	cfg     *domain.PointsConfig
	members map[string]*domain.MemberPoints
	audits  []*domain.PointsAuditEntry
}

func newMockPointsRepo() *mockPointsRepo {
	return &mockPointsRepo{
		members: make(map[string]*domain.MemberPoints),
	}
}

func (r *mockPointsRepo) SaveConfig(_ context.Context, cfg *domain.PointsConfig) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *cfg
	r.cfg = &cp
	return nil
}

func (r *mockPointsRepo) GetConfig(_ context.Context, _ string) (*domain.PointsConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cfg == nil {
		return nil, nil
	}
	cp := *r.cfg
	return &cp, nil
}

func (r *mockPointsRepo) GetMemberPoints(_ context.Context, guildID, userID string) (*domain.MemberPoints, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.members[userID]
	if !ok {
		return &domain.MemberPoints{
			GuildID:      guildID,
			UserID:       userID,
			Points:       0,
			HighestLevel: domain.LevelCurious,
		}, nil
	}
	cp := *m
	return &cp, nil
}

func (r *mockPointsRepo) ApplyPointsTransaction(
	_ context.Context,
	guildID, userID, actorID, activityKey string,
	pointsDelta int,
	reason string,
	checkinDate *time.Time,
) (*domain.AwardResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	m, ok := r.members[userID]
	if !ok {
		m = &domain.MemberPoints{
			GuildID:      guildID,
			UserID:       userID,
			Points:       0,
			HighestLevel: domain.LevelCurious,
		}
		r.members[userID] = m
	}

	if checkinDate != nil && m.LastCheckinDate != nil {
		if m.LastCheckinDate.UTC().Format("2006-01-02") == checkinDate.UTC().Format("2006-01-02") {
			cp := *m
			return &domain.AwardResult{
				Member:           &cp,
				PreviousLevel:    m.HighestLevel,
				NewLevel:         m.HighestLevel,
				LeveledUp:        false,
				AlreadyCheckedIn: true,
			}, nil
		}
	}

	prevLevel := m.HighestLevel
	newPoints := m.Points + pointsDelta
	if newPoints < 0 {
		newPoints = 0
	}
	calcLevel := domain.LevelForPoints(newPoints)
	newHighest := prevLevel
	if calcLevel > newHighest {
		newHighest = calcLevel
	}

	m.Points = newPoints
	m.HighestLevel = newHighest
	if checkinDate != nil {
		d := checkinDate.UTC()
		m.LastCheckinDate = &d
	}

	entry := &domain.PointsAuditEntry{
		ID:          fmt.Sprintf("audit_%d", len(r.audits)+1),
		GuildID:     guildID,
		UserID:      userID,
		ActorID:     actorID,
		ActivityKey: activityKey,
		PointsDelta: pointsDelta,
		PointsAfter: newPoints,
		LevelBefore: prevLevel,
		LevelAfter:  newHighest,
		Reason:      reason,
		CreatedAt:   time.Now().UTC(),
	}
	r.audits = append([]*domain.PointsAuditEntry{entry}, r.audits...)

	cp := *m
	return &domain.AwardResult{
		Member:        &cp,
		AuditEntry:    entry,
		PreviousLevel: prevLevel,
		NewLevel:      newHighest,
		LeveledUp:     newHighest > prevLevel,
	}, nil
}

func (r *mockPointsRepo) GetLeaderboard(_ context.Context, _ string, _ int) ([]*domain.MemberPoints, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var list []*domain.MemberPoints
	for _, m := range r.members {
		cp := *m
		list = append(list, &cp)
	}
	return list, nil
}

func (r *mockPointsRepo) ListAuditLogs(_ context.Context, _, filterUserID string, limit int) ([]*domain.PointsAuditEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.PointsAuditEntry
	for _, a := range r.audits {
		if filterUserID != "" && a.UserID != filterUserID {
			continue
		}
		cp := *a
		out = append(out, &cp)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (r *mockPointsRepo) ListInactiveMembers(_ context.Context, _ string, inactiveBefore time.Time) ([]*domain.MemberPoints, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.MemberPoints
	for _, m := range r.members {
		if m.HighestLevel >= domain.LevelSocialite && m.LastActivityAt().Before(inactiveBefore) {
			cp := *m
			out = append(out, &cp)
		}
	}
	return out, nil
}

func newMockSession(handler func(req *http.Request) (*http.Response, error)) *discordgo.Session {
	s, _ := discordgo.New("Bot mock-token")
	s.Client.Transport = common.MockRoundTripper(handler)
	return s
}

func TestPointsCommandDefinitions(t *testing.T) {
	pubCmd := points.PointsCommandDefinition()
	if pubCmd.Name != "points" {
		t.Fatalf("expected /points command name, got %s", pubCmd.Name)
	}
	pubSubs := map[string]bool{"me": false, "earn": false, "leaderboard": false, "guide": false}
	for _, opt := range pubCmd.Options {
		if _, ok := pubSubs[opt.Name]; ok {
			pubSubs[opt.Name] = true
		}
	}
	for sub, found := range pubSubs {
		if !found {
			t.Errorf("missing expected subcommand %q in /points", sub)
		}
	}

	staffCmd := points.PointsStaffCommandDefinition()
	if staffCmd.Name != "points-staff" {
		t.Fatalf("expected /points-staff command name, got %s", staffCmd.Name)
	}
	staffSubs := map[string]bool{"award": false, "adjust": false, "audit": false, "setup": false, "nsfw-channel": false, "sweep-inactive": false, "post-earn": false}
	for _, opt := range staffCmd.Options {
		if _, ok := staffSubs[opt.Name]; ok {
			staffSubs[opt.Name] = true
		}
	}
	for sub, found := range staffSubs {
		if !found {
			t.Errorf("missing expected subcommand %q in /points-staff", sub)
		}
	}

	nsfwCmd := points.NSFWChannelCommandDefinition()
	if nsfwCmd.Name != "nsfw-channel" {
		t.Fatalf("expected /nsfw-channel command name, got %s", nsfwCmd.Name)
	}
	nsfwSubs := map[string]bool{"lock": false, "unlock": false, "status": false}
	for _, opt := range nsfwCmd.Options {
		if _, ok := nsfwSubs[opt.Name]; ok {
			nsfwSubs[opt.Name] = true
		}
	}
	for sub, found := range nsfwSubs {
		if !found {
			t.Errorf("missing expected subcommand %q in /nsfw-channel", sub)
		}
	}
}

func TestPointsHandler_HandleMessageCreate_DailyCheckin(t *testing.T) {
	repo := newMockPointsRepo()
	svc := service.NewPointsService(repo, nil, nil)
	_ = svc.Init(context.Background(), nil, domain.PointsConfig{
		GuildID:      "guild_1",
		Level1RoleID: "role_lvl1",
	})

	cfg := &config.Config{
		GuildID:           "guild_1",
		HoneypotChannelID: "chan_honeypot",
	}

	session := common.NewMockSessionWithResponse(http.StatusOK, `{}`)
	h := points.NewPointsHandler(svc, cfg, nil, nil)

	// 1. Bot message is ignored (even if >= 40 characters)
	h.HandleMessageCreate(session, &discordgo.MessageCreate{
		Message: &discordgo.Message{
			GuildID:   "guild_1",
			ChannelID: "chan_general",
			Content:   "This is a long bot message with more than forty characters in total.",
			Author:    &discordgo.User{ID: "bot_1", Bot: true},
		},
	})
	mp, _ := repo.GetMemberPoints(context.Background(), "guild_1", "bot_1")
	if mp.Points != 0 {
		t.Fatalf("expected 0 points for bot, got %d", mp.Points)
	}

	// 2. Honeypot channel message is ignored (even if >= 40 characters)
	h.HandleMessageCreate(session, &discordgo.MessageCreate{
		Message: &discordgo.Message{
			GuildID:   "guild_1",
			ChannelID: "chan_honeypot",
			Content:   "Free nitro spam message that has way more than forty characters here!",
			Author:    &discordgo.User{ID: "user_1"},
		},
	})
	mp, _ = repo.GetMemberPoints(context.Background(), "guild_1", "user_1")
	if mp.Points != 0 {
		t.Fatalf("expected 0 points in honeypot channel, got %d", mp.Points)
	}

	// 3. Messages shorter than 40 characters (including whitespace-padded or attachment-only) do NOT count
	shortMessages := []*discordgo.Message{
		{
			GuildID:   "guild_1",
			ChannelID: "chan_general",
			Content:   "Good morning Utopia!", // 20 chars
			Author:    &discordgo.User{ID: "user_1"},
		},
		{
			GuildID:   "guild_1",
			ChannelID: "chan_general",
			Content:   strings.Repeat("a", 39), // 39 chars
			Author:    &discordgo.User{ID: "user_1"},
		},
		{
			GuildID:   "guild_1",
			ChannelID: "chan_general",
			Content:   "     " + strings.Repeat("b", 39) + "     ", // 39 trimmed chars
			Author:    &discordgo.User{ID: "user_1"},
		},
		{
			GuildID:     "guild_1",
			ChannelID:   "chan_general",
			Content:     "short caption",
			Attachments: []*discordgo.MessageAttachment{{ID: "att_1", Filename: "photo.png"}},
			Author:      &discordgo.User{ID: "user_1"},
		},
	}
	for idx, msg := range shortMessages {
		h.HandleMessageCreate(session, &discordgo.MessageCreate{Message: msg})
		mp, _ = repo.GetMemberPoints(context.Background(), "guild_1", "user_1")
		if mp.Points != 0 {
			t.Fatalf("case %d: expected 0 points for message under 40 chars, got %d", idx, mp.Points)
		}
	}

	// 4. First qualifying message of at least 40 characters awards 5 points
	h.HandleMessageCreate(session, &discordgo.MessageCreate{
		Message: &discordgo.Message{
			GuildID:   "guild_1",
			ChannelID: "chan_general",
			Content:   strings.Repeat("x", 40), // exactly 40 chars
			Author:    &discordgo.User{ID: "user_1"},
		},
	})
	mp, _ = repo.GetMemberPoints(context.Background(), "guild_1", "user_1")
	if mp.Points != 5 {
		t.Fatalf("expected 5 points after first 40-char daily message, got %d", mp.Points)
	}

	// 5. Second qualifying message on same UTC day does not award duplicate daily points
	h.HandleMessageCreate(session, &discordgo.MessageCreate{
		Message: &discordgo.Message{
			GuildID:   "guild_1",
			ChannelID: "chan_general",
			Content:   "Another genuine message with well over forty characters in the same day.",
			Author:    &discordgo.User{ID: "user_1"},
		},
	})
	mp, _ = repo.GetMemberPoints(context.Background(), "guild_1", "user_1")
	if mp.Points != 5 {
		t.Fatalf("expected still 5 points on same day, got %d", mp.Points)
	}
}

func TestPointsHandler_CommandsAndComponents(t *testing.T) {
	repo := newMockPointsRepo()
	svc := service.NewPointsService(repo, nil, nil)
	_ = svc.Init(context.Background(), nil, domain.PointsConfig{
		GuildID:      "guild_1",
		ChannelID:    "chan_points",
		Level1RoleID: "role_lvl1",
		Level2RoleID: "role_lvl2",
		Level3RoleID: "role_lvl3",
		Level4RoleID: "role_lvl4",
	})

	cfg := &config.Config{
		GuildID:      "guild_1",
		StaffRoleIDs: []string{"role_staff"},
	}

	session := newMockSession(func(req *http.Request) (*http.Response, error) {
		body := `{}`
		if strings.HasSuffix(req.URL.Path, "/roles") && req.Method == http.MethodGet {
			body = `[{"id":"role_lvl1","name":"Level 1 — The Curious"}]`
		} else if strings.Contains(req.URL.Path, "/messages") {
			body = `{"id":"msg_guide_1"}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(body)),
			Header:     make(http.Header),
		}, nil
	})

	h := points.NewPointsHandler(svc, cfg, nil, nil)

	// 1. Staff awards server_event (25 pts)
	awardInteraction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:      "int_award",
			Token:   "tok_award",
			GuildID: "guild_1",
			Type:    discordgo.InteractionApplicationCommand,
			Member: &discordgo.Member{
				User:  &discordgo.User{ID: "staff_1", Username: "ModAlice"},
				Roles: []string{"role_staff"},
			},
			Data: discordgo.ApplicationCommandInteractionData{
				Name: "points-staff",
				Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{
						Name: "award",
						Type: discordgo.ApplicationCommandOptionSubCommand,
						Options: []*discordgo.ApplicationCommandInteractionDataOption{
							{
								Name:  "member",
								Type:  discordgo.ApplicationCommandOptionUser,
								Value: "member_1",
							},
							{
								Name:  "activity",
								Type:  discordgo.ApplicationCommandOptionString,
								Value: domain.ActivityServerEvent,
							},
							{
								Name:  "note",
								Type:  discordgo.ApplicationCommandOptionString,
								Value: "Friday munch & workshop",
							},
						},
					},
				},
				Resolved: &discordgo.ApplicationCommandInteractionDataResolved{
					Users: map[string]*discordgo.User{
						"member_1": {ID: "member_1", Username: "CuriousBob"},
					},
				},
			},
		},
	}
	h.HandlePointsStaffCommand(session, awardInteraction)

	mp, _ := repo.GetMemberPoints(context.Background(), "guild_1", "member_1")
	if mp.Points != 25 {
		t.Fatalf("expected 25 points after server_event award, got %d", mp.Points)
	}

	// 2. Staff adjusts points (+80 pts -> 105 pts -> Level 2)
	adjustInteraction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:      "int_adjust",
			Token:   "tok_adjust",
			GuildID: "guild_1",
			Type:    discordgo.InteractionApplicationCommand,
			Member: &discordgo.Member{
				User:  &discordgo.User{ID: "staff_1", Username: "ModAlice"},
				Roles: []string{"role_staff"},
			},
			Data: discordgo.ApplicationCommandInteractionData{
				Name: "points-staff",
				Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{
						Name: "adjust",
						Type: discordgo.ApplicationCommandOptionSubCommand,
						Options: []*discordgo.ApplicationCommandInteractionDataOption{
							{
								Name:  "member",
								Type:  discordgo.ApplicationCommandOptionUser,
								Value: "member_1",
							},
							{
								Name:  "amount",
								Type:  discordgo.ApplicationCommandOptionInteger,
								Value: float64(80),
							},
							{
								Name:  "reason",
								Type:  discordgo.ApplicationCommandOptionString,
								Value: "Retroactive event credit",
							},
						},
					},
				},
				Resolved: &discordgo.ApplicationCommandInteractionDataResolved{
					Users: map[string]*discordgo.User{
						"member_1": {ID: "member_1", Username: "CuriousBob"},
					},
				},
			},
		},
	}
	h.HandlePointsStaffCommand(session, adjustInteraction)

	mp, _ = repo.GetMemberPoints(context.Background(), "guild_1", "member_1")
	if mp.Points != 105 || mp.HighestLevel != domain.LevelSocialite {
		t.Fatalf("expected 105 points and Level 2, got %d points and Level %d", mp.Points, mp.HighestLevel)
	}

	// 3. Public /points me, /points earn, /points leaderboard, /points guide
	for _, sub := range []string{"me", "earn", "leaderboard", "guide"} {
		pubInt := &discordgo.InteractionCreate{
			Interaction: &discordgo.Interaction{
				ID:      "int_pub_" + sub,
				Token:   "tok_pub_" + sub,
				GuildID: "guild_1",
				Type:    discordgo.InteractionApplicationCommand,
				Member: &discordgo.Member{
					User: &discordgo.User{ID: "member_1", Username: "CuriousBob"},
				},
				Data: discordgo.ApplicationCommandInteractionData{
					Name: "points",
					Options: []*discordgo.ApplicationCommandInteractionDataOption{
						{
							Name: sub,
							Type: discordgo.ApplicationCommandOptionSubCommand,
						},
					},
				},
			},
		}
		h.HandlePointsCommand(session, pubInt)
	}

	// 4. Staff /points-staff audit, setup, nsfw-channel, post-earn
	for _, sub := range []string{"audit", "setup", "nsfw-channel", "post-earn"} {
		staffInt := &discordgo.InteractionCreate{
			Interaction: &discordgo.Interaction{
				ID:        "int_staff_" + sub,
				Token:     "tok_staff_" + sub,
				GuildID:   "guild_1",
				ChannelID: "chan_gallery",
				Type:      discordgo.InteractionApplicationCommand,
				Member: &discordgo.Member{
					User:  &discordgo.User{ID: "staff_1", Username: "ModAlice"},
					Roles: []string{"role_staff"},
				},
				Data: discordgo.ApplicationCommandInteractionData{
					Name: "points-staff",
					Options: []*discordgo.ApplicationCommandInteractionDataOption{
						{
							Name: sub,
							Type: discordgo.ApplicationCommandOptionSubCommand,
						},
					},
				},
			},
		}
		h.HandlePointsStaffCommand(session, staffInt)
	}

	// 4b. Dedicated /nsfw-channel lock, status, unlock
	for _, sub := range []string{"lock", "status", "unlock"} {
		nsfwInt := &discordgo.InteractionCreate{
			Interaction: &discordgo.Interaction{
				ID:        "int_nsfw_" + sub,
				Token:     "tok_nsfw_" + sub,
				GuildID:   "guild_1",
				ChannelID: "chan_gallery",
				Type:      discordgo.InteractionApplicationCommand,
				Member: &discordgo.Member{
					User:  &discordgo.User{ID: "staff_1", Username: "ModAlice"},
					Roles: []string{"role_staff"},
				},
				Data: discordgo.ApplicationCommandInteractionData{
					Name: "nsfw-channel",
					Options: []*discordgo.ApplicationCommandInteractionDataOption{
						{
							Name: sub,
							Type: discordgo.ApplicationCommandOptionSubCommand,
						},
					},
				},
			},
		}
		h.HandleNSFWChannelCommand(session, nsfwInt)
	}

	// 5. Interactive buttons (My Points & Level, How to Earn Points, Community Leaderboard)
	for _, btnID := range []string{points.PointsMyProfileButtonID, points.PointsHowToEarnButtonID, points.PointsLeaderboardButtonID} {
		btnInt := &discordgo.InteractionCreate{
			Interaction: &discordgo.Interaction{
				ID:      "int_btn_" + btnID,
				Token:   "tok_btn_" + btnID,
				GuildID: "guild_1",
				Type:    discordgo.InteractionMessageComponent,
				Member: &discordgo.Member{
					User: &discordgo.User{ID: "member_1", Username: "CuriousBob"},
				},
				Data: discordgo.MessageComponentInteractionData{
					CustomID: btnID,
				},
			},
		}
		if !h.HandleComponentInteraction(session, btnInt) {
			t.Fatalf("expected button %s to be handled", btnID)
		}
	}

	// 6. Verify rich How to Earn Points embed structure
	earnEmbed := points.BuildHowToEarnPointsEmbed()
	if earnEmbed.Title == "" || len(earnEmbed.Fields) < 5 {
		t.Fatalf("expected rich How to Earn Points embed with title and 5+ structured fields, got title=%q fields=%d", earnEmbed.Title, len(earnEmbed.Fields))
	}
	if !strings.Contains(earnEmbed.Fields[0].Value, "40+ characters") {
		t.Errorf("expected daily check-in field to mention 40+ characters, got %q", earnEmbed.Fields[0].Value)
	}
}

func TestPointsHandler_BootstrapAllVerifiedMembersToLevel4(t *testing.T) {
	t.Parallel()

	repo := newMockPointsRepo()
	svc := service.NewPointsService(repo, nil, nil)
	svc.SetVerificationGate(nil, "role_id_verified")
	_ = svc.Init(context.Background(), nil, domain.PointsConfig{
		GuildID:      "guild_1",
		Level1RoleID: "role_lvl1",
		Level2RoleID: "role_lvl2",
		Level3RoleID: "role_lvl3",
		Level4RoleID: "role_lvl4",
	})

	cfg := &config.Config{
		GuildID:          "guild_1",
		IDVerifiedRoleID: "role_id_verified",
		UnverifiedRoleID: "role_unverified",
		SpammerRoleID:    "role_spammer",
	}

	var mu sync.Mutex
	grantedRoles := make(map[string]map[string]bool)

	session := newMockSession(func(req *http.Request) (*http.Response, error) {
		path := req.URL.Path
		if req.Method == http.MethodGet && strings.HasSuffix(path, "/members") {
			// Return 1 verified human, 1 unverified human, 1 bot, 1 quarantined spammer
			body := `[
				{"user":{"id":"verified_user_1","username":"VerifiedAlice","bot":false},"roles":["role_id_verified"]},
				{"user":{"id":"unverified_user_2","username":"NewbieBob","bot":false},"roles":["role_unverified"]},
				{"user":{"id":"bot_user_3","username":"HelperBot","bot":true},"roles":["role_id_verified"]},
				{"user":{"id":"spammer_user_4","username":"SpamBot","bot":false},"roles":["role_id_verified","role_spammer"]}
			]`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     make(http.Header),
			}, nil
		}
		if req.Method == http.MethodGet && strings.HasSuffix(path, "/members/verified_user_1") {
			body := `{"user":{"id":"verified_user_1","username":"VerifiedAlice","bot":false},"roles":["role_id_verified"]}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     make(http.Header),
			}, nil
		}
		if req.Method == http.MethodPut && strings.Contains(path, "/roles/") {
			parts := strings.Split(path, "/members/")
			if len(parts) == 2 {
				sub := strings.Split(parts[1], "/roles/")
				if len(sub) == 2 {
					uid, rid := sub[0], sub[1]
					mu.Lock()
					if grantedRoles[uid] == nil {
						grantedRoles[uid] = make(map[string]bool)
					}
					grantedRoles[uid][rid] = true
					mu.Unlock()
				}
			}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`[]`)),
			Header:     make(http.Header),
		}, nil
	})

	h := points.NewPointsHandler(svc, cfg, nil, nil)
	upgraded, err := h.BootstrapAllVerifiedMembersToLevel4(context.Background(), session, "guild_1", "script_bootstrap")
	if err != nil {
		t.Fatalf("unexpected BootstrapAllVerifiedMembersToLevel4 error: %v", err)
	}
	if upgraded != 1 {
		t.Fatalf("expected exactly 1 verified human member to be upgraded, got %d", upgraded)
	}

	mp, _ := repo.GetMemberPoints(context.Background(), "guild_1", "verified_user_1")
	if mp.Points != 600 || mp.HighestLevel != domain.LevelInnerCircle {
		t.Fatalf("expected verified_user_1 to have 600 points and Level 4, got %d pts and level %d", mp.Points, mp.HighestLevel)
	}

	mu.Lock()
	userGranted := grantedRoles["verified_user_1"]
	mu.Unlock()
	if !userGranted["role_lvl4"] {
		t.Fatalf("expected verified_user_1 to be granted role_lvl4, got %v", userGranted)
	}
}
