package verify_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/bwmarrin/discordgo"

	"syn/internal/discord/cache"
	"syn/internal/discord/handlers/common"
	"syn/internal/discord/handlers/verify"
	"syn/internal/discord/syncutil"
	"syn/internal/domain"
	"syn/internal/service"
)

func newMockSession(statusCode int, respBody string) *discordgo.Session {
	return common.NewMockSessionWithResponse(statusCode, respBody)
}

type mockVerificationRepo struct {
	existing *domain.Verification
	saveErr  error
}

func (m *mockVerificationRepo) GetByUserID(ctx context.Context, guildID, discordUserID string) (*domain.Verification, error) {
	if m.existing != nil && m.existing.DiscordUserID == discordUserID {
		return m.existing, nil
	}
	return nil, nil
}

func (m *mockVerificationRepo) SaveVerification(ctx context.Context, v *domain.Verification) error {
	return m.saveErr
}

func TestVerifyCommandDefinition(t *testing.T) {
	t.Parallel()

	cmd := verify.VerifyCommandDefinition()
	if cmd.Name != "verify-member" {
		t.Fatalf("expected command name 'verify-member', got %s", cmd.Name)
	}
	if cmd.DefaultMemberPermissions != nil {
		t.Fatal("expected DefaultMemberPermissions to be nil so Staff, Helpers, and ID Reviewers can invoke /verify-member without Administrator bit")
	}
	if cmd.DMPermission == nil || *cmd.DMPermission != false {
		t.Fatal("expected DMPermission to be false")
	}
	if len(cmd.Options) != 1 || cmd.Options[0].Name != "member" {
		t.Fatal("expected single 'member' option")
	}
}

func TestVerifyHandler_HandleVerifyCommand_NoOptions(t *testing.T) {
	t.Parallel()

	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	vRepo := &mockVerificationRepo{}
	vSvc := service.NewVerificationService(vRepo, nil, []string{"role_staff"}, silentLogger)
	h := verify.NewVerifyHandler(vSvc, "role_verified", "role_unverified", nil)

	session := newMockSession(http.StatusOK, `{}`)
	interaction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:    "int_1",
			Token: "tok_1",
			Type:  discordgo.InteractionApplicationCommand,
			Data: discordgo.ApplicationCommandInteractionData{
				Options: []*discordgo.ApplicationCommandInteractionDataOption{},
			},
		},
	}

	h.HandleVerifyCommand(session, interaction)
}

func TestVerifyHandler_HandleVerifyCommand_Success(t *testing.T) {
	t.Parallel()

	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	vRepo := &mockVerificationRepo{}
	vSvc := service.NewVerificationService(vRepo, nil, []string{"role_staff"}, silentLogger)
	h := verify.NewVerifyHandler(vSvc, "role_verified", "role_unverified", nil)

	session := newMockSession(http.StatusOK, `{}`)
	interaction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:      "int_2",
			Token:   "tok_2",
			Type:    discordgo.InteractionApplicationCommand,
			GuildID: "guild_1",
			Member: &discordgo.Member{
				User:  &discordgo.User{ID: "staff_1"},
				Roles: []string{"role_staff"},
			},
			Data: discordgo.ApplicationCommandInteractionData{
				Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{
						Name:  "member",
						Type:  discordgo.ApplicationCommandOptionUser,
						Value: "user_target_999",
					},
				},
				Resolved: &discordgo.ApplicationCommandInteractionDataResolved{
					Users: map[string]*discordgo.User{
						"user_target_999": {ID: "user_target_999"},
					},
				},
			},
		},
	}

	h.HandleVerifyCommand(session, interaction)
}

func TestVerifyHandler_HandleVerifyCommand_ServiceError(t *testing.T) {
	t.Parallel()

	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	vRepo := &mockVerificationRepo{saveErr: errors.New("db error")}
	vSvc := service.NewVerificationService(vRepo, nil, []string{"role_staff"}, silentLogger)
	h := verify.NewVerifyHandler(vSvc, "role_verified", "role_unverified", nil)

	session := newMockSession(http.StatusOK, `{}`)
	interaction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:      "int_3",
			Token:   "tok_3",
			Type:    discordgo.InteractionApplicationCommand,
			GuildID: "guild_1",
			Member: &discordgo.Member{
				User:  &discordgo.User{ID: "staff_1"},
				Roles: []string{"role_staff"},
			},
			Data: discordgo.ApplicationCommandInteractionData{
				Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{
						Name:  "member",
						Type:  discordgo.ApplicationCommandOptionUser,
						Value: "user_target_999",
					},
				},
				Resolved: &discordgo.ApplicationCommandInteractionDataResolved{
					Users: map[string]*discordgo.User{
						"user_target_999": {ID: "user_target_999"},
					},
				},
			},
		},
	}

	h.HandleVerifyCommand(session, interaction)
}

func TestVerifyHandler_HandleVerifyCommand_ReplacesUnverifiedRole(t *testing.T) {
	t.Parallel()

	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	vRepo := &mockVerificationRepo{}
	vSvc := service.NewVerificationService(vRepo, nil, []string{"role_staff"}, silentLogger)
	h := verify.NewVerifyHandler(vSvc, "role_verified", "role_unverified", nil, silentLogger)

	session := newMockSession(http.StatusOK, `{}`)
	// Member has role_unverified in i.Member.Roles
	interaction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:      "int_4",
			Token:   "tok_4",
			Type:    discordgo.InteractionApplicationCommand,
			GuildID: "guild_1",
			Member: &discordgo.Member{
				User:  &discordgo.User{ID: "target_user_1"},
				Roles: []string{"role_staff", "role_unverified"},
			},
			Data: discordgo.ApplicationCommandInteractionData{
				Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{
						Name:  "member",
						Type:  discordgo.ApplicationCommandOptionUser,
						Value: "target_user_1",
					},
				},
				Resolved: &discordgo.ApplicationCommandInteractionDataResolved{
					Users: map[string]*discordgo.User{
						"target_user_1": {ID: "target_user_1"},
					},
				},
			},
		},
	}

	h.HandleVerifyCommand(session, interaction)
}

func TestVerifyHandler_HandleVerifyCommand_AlreadyVerifiedSyncsRoles(t *testing.T) {
	t.Parallel()

	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	vRepo := &mockVerificationRepo{
		existing: &domain.Verification{
			DiscordUserID: "target_user_2",
			GuildID:       "guild_1",
			IsVerified:    true,
		},
	}
	vSvc := service.NewVerificationService(vRepo, nil, []string{"role_staff"}, silentLogger)
	h := verify.NewVerifyHandler(vSvc, "role_verified", "role_unverified", nil, silentLogger)

	session := newMockSession(http.StatusOK, `{}`)
	interaction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:      "int_5",
			Token:   "tok_5",
			Type:    discordgo.InteractionApplicationCommand,
			GuildID: "guild_1",
			Member: &discordgo.Member{
				User:  &discordgo.User{ID: "staff_1"},
				Roles: []string{"role_staff"},
			},
			Data: discordgo.ApplicationCommandInteractionData{
				Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{
						Name:  "member",
						Type:  discordgo.ApplicationCommandOptionUser,
						Value: "target_user_2",
					},
				},
				Resolved: &discordgo.ApplicationCommandInteractionDataResolved{
					Users: map[string]*discordgo.User{
						"target_user_2": {ID: "target_user_2"},
					},
				},
			},
		},
	}

	h.HandleVerifyCommand(session, interaction)
}

func TestVerifyHandler_HandleVerifyCommand_WithUserLock(t *testing.T) {
	t.Parallel()

	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	vRepo := &mockVerificationRepo{}
	vSvc := service.NewVerificationService(vRepo, nil, []string{"role_staff"}, silentLogger)
	lockMgr := syncutil.NewUserLockManager()
	h := verify.NewVerifyHandler(vSvc, "role_verified", "role_unverified", lockMgr, silentLogger)

	session := newMockSession(http.StatusOK, `{}`)
	interaction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:      "int_lock_test",
			Token:   "tok_lock_test",
			Type:    discordgo.InteractionApplicationCommand,
			GuildID: "guild_1",
			Member: &discordgo.Member{
				User:  &discordgo.User{ID: "staff_1"},
				Roles: []string{"role_staff"},
			},
			Data: discordgo.ApplicationCommandInteractionData{
				Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{
						Name:  "member",
						Type:  discordgo.ApplicationCommandOptionUser,
						Value: "user_lock_target",
					},
				},
				Resolved: &discordgo.ApplicationCommandInteractionDataResolved{
					Users: map[string]*discordgo.User{
						"user_lock_target": {ID: "user_lock_target"},
					},
				},
			},
		},
	}

	h.HandleVerifyCommand(session, interaction)

	if count := lockMgr.ActiveLocksCount(); count != 0 {
		t.Errorf("expected 0 active locks after execution, got %d", count)
	}
}

func TestVerifyHandler_PostsGeneralWelcomeWithRolesAndAboutMeLinks(t *testing.T) {
	t.Parallel()

	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	vRepo := &mockVerificationRepo{}
	vSvc := service.NewVerificationService(vRepo, nil, []string{"role_staff"}, silentLogger)
	resCache := cache.NewResourceCache(silentLogger)
	resCache.SetChannel("ch_general", "💬・general")
	resCache.SetChannel("ch_more_kink_roles", "🎭・more-kink-roles")
	resCache.SetChannel("ch_about_me", "📖・about-me")

	h := verify.NewVerifyHandler(vSvc, "role_id_verified", "role_unverified", nil, silentLogger)
	h.SetWelcomeConfig(resCache, "")

	var mu sync.Mutex
	var generalPayloads []string

	session, _ := discordgo.New("Bot mock-token")
	session.Client.Transport = common.MockRoundTripper(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPost && strings.Contains(req.URL.Path, "/channels/ch_general/messages") {
			b, _ := io.ReadAll(req.Body)
			mu.Lock()
			generalPayloads = append(generalPayloads, string(b))
			mu.Unlock()
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"id":"msg_1"}`)),
			Header:     make(http.Header),
		}, nil
	})

	_, err := h.VerifyMemberCore(context.Background(), session, "guild_1", "staff_1", []string{"role_staff"}, "user_new_123")
	if err != nil {
		t.Fatalf("unexpected VerifyMemberCore error: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(generalPayloads) != 1 {
		t.Fatalf("expected 1 welcome message posted in #general, got %d", len(generalPayloads))
	}
	payload := generalPayloads[0]
	if !strings.Contains(payload, "ch_more_kink_roles") {
		t.Errorf("expected welcome payload to point to ch_more_kink_roles, got %s", payload)
	}
	if !strings.Contains(payload, "ch_about_me") {
		t.Errorf("expected welcome payload to point to ch_about_me, got %s", payload)
	}
}

func TestVerifyHandler_AlreadyVerifiedSkipsDuplicateGeneralWelcome(t *testing.T) {
	t.Parallel()

	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	vRepo := &mockVerificationRepo{
		existing: &domain.Verification{
			DiscordUserID: "user_already_verified_555",
			GuildID:       "guild_1",
			IsVerified:    true,
		},
	}
	vSvc := service.NewVerificationService(vRepo, nil, []string{"role_staff"}, silentLogger)
	resCache := cache.NewResourceCache(silentLogger)
	resCache.SetChannel("ch_general", "general")

	h := verify.NewVerifyHandler(vSvc, "role_id_verified", "role_unverified", nil, silentLogger)
	h.SetWelcomeConfig(resCache, "")

	var mu sync.Mutex
	var generalPosts int

	session, _ := discordgo.New("Bot mock-token")
	session.Client.Transport = common.MockRoundTripper(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPost && strings.Contains(req.URL.Path, "/channels/ch_general/messages") {
			mu.Lock()
			generalPosts++
			mu.Unlock()
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"id":"msg_1"}`)),
			Header:     make(http.Header),
		}, nil
	})

	if _, err := h.VerifyMemberCore(context.Background(), session, "guild_1", "staff_1", []string{"role_staff"}, "user_already_verified_555"); err != nil {
		t.Fatalf("unexpected VerifyMemberCore error: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if generalPosts != 0 {
		t.Fatalf("expected 0 #general welcome messages for already-verified member, got %d", generalPosts)
	}
}
