package shameboard

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/config"
	"syn/internal/discord/cache"
	"syn/internal/domain"
	"syn/internal/service"
)

type fakeShameDiscord struct {
	mu           sync.Mutex
	sentMessages []*discordgo.MessageSend
	editedMsgs   []*discordgo.MessageEdit
	responses    []*discordgo.InteractionResponse
}

func (f *fakeShameDiscord) ChannelMessageSendComplex(_ string, data *discordgo.MessageSend, _ ...discordgo.RequestOption) (*discordgo.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sentMessages = append(f.sentMessages, data)
	return &discordgo.Message{ID: "msg_shame_100"}, nil
}

func (f *fakeShameDiscord) ChannelMessageEditComplex(m *discordgo.MessageEdit, _ ...discordgo.RequestOption) (*discordgo.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.editedMsgs = append(f.editedMsgs, m)
	return &discordgo.Message{ID: m.ID}, nil
}

func (f *fakeShameDiscord) InteractionRespond(_ *discordgo.Interaction, resp *discordgo.InteractionResponse, _ ...discordgo.RequestOption) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.responses = append(f.responses, resp)
	return nil
}

func (f *fakeShameDiscord) lastResponse() *discordgo.InteractionResponse {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.responses) == 0 {
		return nil
	}
	return f.responses[len(f.responses)-1]
}

type memShameRepo struct {
	mu      sync.Mutex
	cfg     map[string]*domain.ShameBoardConfig
	entries map[string]*domain.ShameBoardEntry
}

func newMemShameRepo() *memShameRepo {
	return &memShameRepo{
		cfg:     make(map[string]*domain.ShameBoardConfig),
		entries: make(map[string]*domain.ShameBoardEntry),
	}
}

func (m *memShameRepo) GetConfig(_ context.Context, guildID string) (*domain.ShameBoardConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.cfg[guildID]; ok {
		cp := *c
		return &cp, nil
	}
	return nil, nil
}

func (m *memShameRepo) SaveConfig(_ context.Context, cfg *domain.ShameBoardConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *cfg
	m.cfg[cfg.GuildID] = &cp
	return nil
}

func (m *memShameRepo) CreateEntry(_ context.Context, entry *domain.ShameBoardEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry.ID = "entry-uuid-1234"
	cp := *entry
	m.entries[entry.ID] = &cp
	return nil
}

func (m *memShameRepo) UpdateMessageID(_ context.Context, entryID, messageID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[entryID]
	if !ok {
		return domain.ErrShameEntryNotFound
	}
	e.MessageID = messageID
	return nil
}

func (m *memShameRepo) GetEntryByID(_ context.Context, entryID string) (*domain.ShameBoardEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[entryID]
	if !ok {
		return nil, domain.ErrShameEntryNotFound
	}
	cp := *e
	return &cp, nil
}

func (m *memShameRepo) SetApology(_ context.Context, entryID, apologyText string, at time.Time) (*domain.ShameBoardEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[entryID]
	if !ok {
		return nil, domain.ErrShameEntryNotFound
	}
	t := at
	e.ApologyText = apologyText
	e.ApologyAt = &t
	e.ApologyRemovedBy = ""
	e.ApologyRemovedReason = ""
	e.ApologyRemovedAt = nil
	cp := *e
	return &cp, nil
}

func (m *memShameRepo) RemoveApology(_ context.Context, entryID, moderatorID, reason string, at time.Time) (*domain.ShameBoardEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[entryID]
	if !ok {
		return nil, domain.ErrShameEntryNotFound
	}
	t := at
	e.ApologyText = ""
	e.ApologyAt = nil
	e.ApologyRemovedBy = moderatorID
	e.ApologyRemovedReason = reason
	e.ApologyRemovedAt = &t
	cp := *e
	return &cp, nil
}

func (m *memShameRepo) GetStats(_ context.Context, guildID string) (*domain.ShameBoardStats, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := &domain.ShameBoardStats{}
	for _, e := range m.entries {
		if e.GuildID == guildID {
			st.TotalEntries++
			if e.ApologyText != "" {
				st.ActiveApologies++
			}
			if e.ApologyRemovedBy != "" {
				st.RemovedApologies++
			}
		}
	}
	return st, nil
}

func TestShameBoardHandler_FullWorkflow(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	repo := newMemShameRepo()
	svc := service.NewShameBoardService(repo, nil, []string{"role_staff"}, logger)
	cfg := &config.Config{
		GuildID:             "guild_1",
		ShameBoardChannelID: "chan_shame",
	}
	resCache := cache.NewResourceCache(logger)
	handler := NewShameBoardHandler(svc, cfg, resCache, logger)
	client := &fakeShameDiscord{}

	// 1. Warning is recorded and posted to Shame Board
	warning := &domain.UserWarning{
		ID:             "warn_1",
		GuildID:        "guild_1",
		UserID:         "user_shamed",
		AdminID:        "mod_issuer",
		Reason:         "Ignoring safeword protocol",
		RuleMatched:    "Rule 2: Consent & Safewords",
		MessageContent: "ignored stop request in chat",
		CreatedAt:      time.Now().UTC(),
	}
	handler.postWarningWithClient(context.Background(), client, warning, 1)

	if len(client.sentMessages) != 1 {
		t.Fatalf("expected 1 shame board post, got %d", len(client.sentMessages))
	}
	post := client.sentMessages[0]
	if len(post.Embeds) != 1 {
		t.Fatalf("expected 1 embed on shame board post, got %d", len(post.Embeds))
	}
	embed := post.Embeds[0]
	assertEmbedFieldContains(t, embed, "👤 Warned Member", "<@user_shamed>")
	assertEmbedFieldContains(t, embed, "🛡️ Warned By", "<@mod_issuer>")
	assertEmbedFieldContains(t, embed, "⚖️ Infraction", "Ignoring safeword protocol")
	assertEmbedFieldContains(t, embed, "📜 Rule / Policy", "Rule 2: Consent & Safewords")

	// Initially: Submit Apology enabled, Remove Apology disabled
	row := post.Components[0].(discordgo.ActionsRow)
	apologyBtn := row.Components[0].(discordgo.Button)
	removeBtn := row.Components[1].(discordgo.Button)
	if apologyBtn.Label != "Submit Apology" || apologyBtn.Disabled {
		t.Fatalf("unexpected initial apology button: %+v", apologyBtn)
	}
	if removeBtn.Label != "Remove Apology" || !removeBtn.Disabled {
		t.Fatalf("expected Remove Apology button to start disabled: %+v", removeBtn)
	}

	// 2. Bystander clicking Submit Apology is denied
	bystanderClick := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			GuildID: "guild_1",
			Type:    discordgo.InteractionMessageComponent,
			Member:  &discordgo.Member{User: &discordgo.User{ID: "user_bystander"}},
			Data:    discordgo.MessageComponentInteractionData{CustomID: ShameApologyButtonPrefix + "entry-uuid-1234"},
		},
	}
	if !handler.handleComponentWithClient(client, bystanderClick) {
		t.Fatal("expected component interaction to be handled")
	}
	if resp := client.lastResponse(); resp.Type != discordgo.InteractionResponseChannelMessageWithSource || !strings.Contains(resp.Data.Content, "Access Denied") {
		t.Fatalf("expected ephemeral Access Denied for bystander, got %+v", resp)
	}

	// 3. Shamed user clicking Submit Apology receives the apology modal
	shamedClick := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			GuildID: "guild_1",
			Type:    discordgo.InteractionMessageComponent,
			Member:  &discordgo.Member{User: &discordgo.User{ID: "user_shamed"}},
			Data:    discordgo.MessageComponentInteractionData{CustomID: ShameApologyButtonPrefix + "entry-uuid-1234"},
		},
	}
	if !handler.handleComponentWithClient(client, shamedClick) {
		t.Fatal("expected shamed user apology click to be handled")
	}
	if resp := client.lastResponse(); resp.Type != discordgo.InteractionResponseModal || resp.Data.CustomID != ShameApologyModalPrefix+"entry-uuid-1234" {
		t.Fatalf("expected apology modal for shamed user, got %+v", resp)
	}

	// 4. Shamed user submits apology modal -> edits Shame Board post & enables Remove Apology button
	apologySubmit := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			GuildID:   "guild_1",
			ChannelID: "chan_shame",
			Type:      discordgo.InteractionModalSubmit,
			Member:    &discordgo.Member{User: &discordgo.User{ID: "user_shamed"}},
			Data: discordgo.ModalSubmitInteractionData{
				CustomID: ShameApologyModalPrefix + "entry-uuid-1234",
				Components: []discordgo.MessageComponent{
					&discordgo.ActionsRow{
						Components: []discordgo.MessageComponent{
							&discordgo.TextInput{
								CustomID: ShameApologyInputID,
								Value:    "Sorry not sorry lol",
							},
						},
					},
				},
			},
		},
	}
	if !handler.handleModalWithClient(client, apologySubmit) {
		t.Fatal("expected apology modal submit to be handled")
	}
	if len(client.editedMsgs) != 1 {
		t.Fatalf("expected shame board message to be edited once, got %d", len(client.editedMsgs))
	}
	editedAfterApology := client.editedMsgs[0]
	if editedAfterApology.ID != "msg_shame_100" {
		t.Fatalf("expected edit on msg_shame_100, got %q", editedAfterApology.ID)
	}
	assertEmbedFieldContains(t, (*editedAfterApology.Embeds)[0], "📝 Apology / Response", "Sorry not sorry lol")
	rowAfterApology := (*editedAfterApology.Components)[0].(discordgo.ActionsRow)
	if rowAfterApology.Components[0].(discordgo.Button).Label != "Edit Apology" {
		t.Fatalf("expected button 1 to change to Edit Apology")
	}
	if rowAfterApology.Components[1].(discordgo.Button).Disabled {
		t.Fatalf("expected Remove Apology button to be enabled once apology is posted")
	}

	// 5. Non-mod clicking Remove Apology is denied
	nonModRemoveClick := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			GuildID: "guild_1",
			Type:    discordgo.InteractionMessageComponent,
			Member:  &discordgo.Member{User: &discordgo.User{ID: "user_shamed"}, Roles: []string{"role_member"}},
			Data:    discordgo.MessageComponentInteractionData{CustomID: ShameRemoveApologyButtonPrefix + "entry-uuid-1234"},
		},
	}
	if !handler.handleComponentWithClient(client, nonModRemoveClick) {
		t.Fatal("expected remove click to be handled")
	}
	if resp := client.lastResponse(); resp.Type != discordgo.InteractionResponseChannelMessageWithSource || !strings.Contains(resp.Data.Content, "Access Denied") {
		t.Fatalf("expected Access Denied for non-mod remove click, got %+v", resp)
	}

	// 6. Moderator clicking Remove Apology gets the removal reason modal
	modRemoveClick := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			GuildID: "guild_1",
			Type:    discordgo.InteractionMessageComponent,
			Member:  &discordgo.Member{User: &discordgo.User{ID: "mod_reviewer"}, Roles: []string{"role_staff"}},
			Data:    discordgo.MessageComponentInteractionData{CustomID: ShameRemoveApologyButtonPrefix + "entry-uuid-1234"},
		},
	}
	if !handler.handleComponentWithClient(client, modRemoveClick) {
		t.Fatal("expected mod remove click to be handled")
	}
	if resp := client.lastResponse(); resp.Type != discordgo.InteractionResponseModal || resp.Data.CustomID != ShameRemoveApologyModalPrefix+"entry-uuid-1234" {
		t.Fatalf("expected remove apology modal for moderator, got %+v", resp)
	}

	// 7. Moderator submits removal modal -> clears apology, posts removal notice, disables Remove Apology
	modRemoveSubmit := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			GuildID:   "guild_1",
			ChannelID: "chan_shame",
			Type:      discordgo.InteractionModalSubmit,
			Member:    &discordgo.Member{User: &discordgo.User{ID: "mod_reviewer"}, Roles: []string{"role_staff"}},
			Data: discordgo.ModalSubmitInteractionData{
				CustomID: ShameRemoveApologyModalPrefix + "entry-uuid-1234",
				Components: []discordgo.MessageComponent{
					&discordgo.ActionsRow{
						Components: []discordgo.MessageComponent{
							&discordgo.TextInput{
								CustomID: ShameRemoveReasonInputID,
								Value:    "Sarcastic and not contrite",
							},
						},
					},
				},
			},
		},
	}
	if !handler.handleModalWithClient(client, modRemoveSubmit) {
		t.Fatal("expected mod remove modal submit to be handled")
	}
	if len(client.editedMsgs) != 2 {
		t.Fatalf("expected shame board message to be edited twice, got %d", len(client.editedMsgs))
	}
	editedAfterRemoval := client.editedMsgs[1]
	assertEmbedFieldContains(t, (*editedAfterRemoval.Embeds)[0], "🚫 Apology Removed by Moderation", "<@mod_reviewer>")
	assertEmbedFieldContains(t, (*editedAfterRemoval.Embeds)[0], "🚫 Apology Removed by Moderation", "Sarcastic and not contrite")
	rowAfterRemoval := (*editedAfterRemoval.Components)[0].(discordgo.ActionsRow)
	if rowAfterRemoval.Components[0].(discordgo.Button).Label != "Submit Apology" {
		t.Fatalf("expected button 1 to return to Submit Apology after removal")
	}
	if !rowAfterRemoval.Components[1].(discordgo.Button).Disabled {
		t.Fatalf("expected Remove Apology button to be disabled after removal")
	}
}

func TestShameBoardHandler_SetupAndStatusCommands(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	repo := newMemShameRepo()
	svc := service.NewShameBoardService(repo, nil, []string{"role_staff"}, logger)
	cfg := &config.Config{GuildID: "guild_1"}
	handler := NewShameBoardHandler(svc, cfg, nil, logger)
	client := &fakeShameDiscord{}

	// Non-staff denied
	nonStaffCmd := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			GuildID:   "guild_1",
			ChannelID: "chan_123",
			Type:      discordgo.InteractionApplicationCommand,
			Member:    &discordgo.Member{User: &discordgo.User{ID: "user_1"}},
			Data: discordgo.ApplicationCommandInteractionData{
				Name: "shameboard",
				Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{Name: "setup", Type: discordgo.ApplicationCommandOptionSubCommand},
				},
			},
		},
	}
	handler.handleCommandWithClient(client, nonStaffCmd)
	if resp := client.lastResponse(); !strings.Contains(resp.Data.Content, "Access Denied") {
		t.Fatalf("expected Access Denied for non-staff /shameboard setup, got %+v", resp)
	}

	// Staff runs /shameboard setup channel:chan_999
	staffSetupCmd := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			GuildID:   "guild_1",
			ChannelID: "chan_123",
			Type:      discordgo.InteractionApplicationCommand,
			Member:    &discordgo.Member{User: &discordgo.User{ID: "mod_1"}, Roles: []string{"role_staff"}},
			Data: discordgo.ApplicationCommandInteractionData{
				Name: "shameboard",
				Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{
						Name: "setup",
						Type: discordgo.ApplicationCommandOptionSubCommand,
						Options: []*discordgo.ApplicationCommandInteractionDataOption{
							{Name: "channel", Type: discordgo.ApplicationCommandOptionChannel, Value: "chan_999"},
						},
					},
				},
			},
		},
	}
	handler.handleCommandWithClient(client, staffSetupCmd)
	if got := svc.ChannelID("guild_1"); got != "chan_999" {
		t.Fatalf("expected channel chan_999 to be configured, got %q", got)
	}

	// Staff runs /shameboard status
	staffStatusCmd := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			GuildID: "guild_1",
			Type:    discordgo.InteractionApplicationCommand,
			Member:  &discordgo.Member{User: &discordgo.User{ID: "mod_1"}, Roles: []string{"role_staff"}},
			Data: discordgo.ApplicationCommandInteractionData{
				Name: "shameboard",
				Options: []*discordgo.ApplicationCommandInteractionDataOption{
					{Name: "status", Type: discordgo.ApplicationCommandOptionSubCommand},
				},
			},
		},
	}
	handler.handleCommandWithClient(client, staffStatusCmd)
	if resp := client.lastResponse(); len(resp.Data.Embeds) != 1 || !strings.Contains(resp.Data.Embeds[0].Fields[0].Value, "<#chan_999>") {
		t.Fatalf("expected status embed with <#chan_999>, got %+v", resp.Data)
	}
}

func assertEmbedFieldContains(t *testing.T, embed *discordgo.MessageEmbed, fieldName, substr string) {
	t.Helper()
	for _, f := range embed.Fields {
		if f.Name == fieldName {
			if !strings.Contains(f.Value, substr) {
				t.Errorf("field %q value %q does not contain %q", fieldName, f.Value, substr)
			}
			return
		}
	}
	t.Errorf("embed missing expected field %q", fieldName)
}
