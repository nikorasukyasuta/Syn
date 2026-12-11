package temp_voice_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/bwmarrin/discordgo"

	"syn/internal/config"
	"syn/internal/discord/handlers/common"
	"syn/internal/discord/handlers/temp_voice"
	"syn/internal/domain"
	"syn/internal/service"
)

type mockTempVoiceRepo struct {
	channels map[string]*domain.TempVoiceChannel
	banned   map[string]bool
}

func newMockTempVoiceRepo() *mockTempVoiceRepo {
	return &mockTempVoiceRepo{
		channels: make(map[string]*domain.TempVoiceChannel),
		banned:   make(map[string]bool),
	}
}

func (r *mockTempVoiceRepo) CreateChannel(_ context.Context, ch *domain.TempVoiceChannel) error {
	cp := *ch
	r.channels[ch.ChannelID] = &cp
	return nil
}

func (r *mockTempVoiceRepo) ListChannels(_ context.Context, _ string) ([]*domain.TempVoiceChannel, error) {
	var list []*domain.TempVoiceChannel
	for _, tc := range r.channels {
		cp := *tc
		list = append(list, &cp)
	}
	return list, nil
}

func (r *mockTempVoiceRepo) SetOwner(_ context.Context, channelID, ownerID string) error {
	if tc, ok := r.channels[channelID]; ok {
		tc.OwnerID = ownerID
	}
	return nil
}

func (r *mockTempVoiceRepo) SetLocked(_ context.Context, channelID string, locked bool) error {
	if tc, ok := r.channels[channelID]; ok {
		tc.Locked = locked
	}
	return nil
}

func (r *mockTempVoiceRepo) DeleteChannel(_ context.Context, channelID string) error {
	delete(r.channels, channelID)
	return nil
}

func (r *mockTempVoiceRepo) ListBans(_ context.Context, _ string) ([]string, error) {
	var list []string
	for id := range r.banned {
		list = append(list, id)
	}
	return list, nil
}

func (r *mockTempVoiceRepo) CreateBan(_ context.Context, _, userID, _ string) error {
	r.banned[userID] = true
	return nil
}

func (r *mockTempVoiceRepo) DeleteBan(_ context.Context, _, userID string) error {
	delete(r.banned, userID)
	return nil
}

func TestTempVoiceCommandDefinition(t *testing.T) {
	cmd := temp_voice.TempVoiceCommandDefinition()
	if cmd.Name != "vc" {
		t.Fatalf("expected command name 'vc', got %s", cmd.Name)
	}
	expectedSubcommands := map[string]bool{
		"rename":   false,
		"limit":    false,
		"lock":     false,
		"unlock":   false,
		"permit":   false,
		"deny":     false,
		"kick":     false,
		"transfer": false,
		"claim":    false,
		"delete":   false,
		"ban":      false,
		"unban":    false,
	}
	for _, opt := range cmd.Options {
		if _, ok := expectedSubcommands[opt.Name]; ok {
			expectedSubcommands[opt.Name] = true
		}
	}
	for sub, found := range expectedSubcommands {
		if !found {
			t.Errorf("missing expected subcommand %q in /vc", sub)
		}
	}
}

func TestTempVoiceHandler_ComponentInteraction(t *testing.T) {
	repo := newMockTempVoiceRepo()
	svc := service.NewTempVoiceService(repo, nil, nil)
	_ = svc.Track(context.Background(), "chan_tvc_1", "guild_1", "owner_1")
	_ = svc.SetLocked(context.Background(), "chan_tvc_1", true)

	cfg := &config.Config{GuildID: "guild_1"}
	h := temp_voice.NewTempVoiceHandler(svc, cfg, nil, nil)
	session := common.NewMockSessionWithResponse(http.StatusOK, `{}`)

	// Join Request Button click
	reqInteraction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:      "int_tvc_req",
			Token:   "tok_tvc_req",
			GuildID: "guild_1",
			Type:    discordgo.InteractionMessageComponent,
			Member: &discordgo.Member{
				User: &discordgo.User{ID: "visitor_2", Username: "Visitor"},
			},
			Data: discordgo.MessageComponentInteractionData{
				CustomID: "tvc_req:chan_tvc_1",
			},
		},
	}

	handled := h.HandleComponentInteraction(session, reqInteraction)
	if !handled {
		t.Fatal("expected request button to be handled")
	}

	// Decision Accept Button click
	acceptInteraction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:      "int_tvc_ok",
			Token:   "tok_tvc_ok",
			GuildID: "guild_1",
			Type:    discordgo.InteractionMessageComponent,
			Member: &discordgo.Member{
				User: &discordgo.User{ID: "owner_1", Username: "Owner"},
			},
			Data: discordgo.MessageComponentInteractionData{
				CustomID: "tvc_ok:chan_tvc_1:visitor_2",
			},
		},
	}

	handled = h.HandleComponentInteraction(session, acceptInteraction)
	if !handled {
		t.Fatal("expected accept decision button to be handled")
	}

	// Non-temp voice button
	otherInteraction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:   "int_other",
			Type: discordgo.InteractionMessageComponent,
			Data: discordgo.MessageComponentInteractionData{
				CustomID: "btn_other_thing",
			},
		},
	}
	handled = h.HandleComponentInteraction(session, otherInteraction)
	if handled {
		t.Fatal("expected non-temp voice custom_id to not be handled")
	}
}
