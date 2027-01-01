package discord

import (
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bwmarrin/discordgo"

	"syn/internal/config"
	"syn/internal/discord/cache"
	"syn/internal/discord/handlers/challenge"
	"syn/internal/discord/handlers/filter"
	"syn/internal/discord/handlers/flash"
	"syn/internal/discord/handlers/health"
	"syn/internal/discord/handlers/honeypot"
	"syn/internal/discord/handlers/id_verify"
	"syn/internal/discord/handlers/legal"
	"syn/internal/discord/handlers/member"
	"syn/internal/discord/handlers/points"
	"syn/internal/discord/handlers/quote"
	"syn/internal/discord/handlers/reaction_role"
	"syn/internal/discord/handlers/safeword"
	"syn/internal/discord/handlers/shameboard"
	"syn/internal/discord/handlers/spoiler_ttl"
	"syn/internal/discord/handlers/temp_voice"
	"syn/internal/discord/handlers/template"
	"syn/internal/discord/handlers/ticket"
	"syn/internal/discord/handlers/verify"
	versionhandler "syn/internal/discord/handlers/version"
	"syn/internal/discord/queue"
	"syn/internal/discord/syncutil"
	"syn/internal/service"
)

func TestNewBot_Success(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{
		DiscordToken:     "mock_token",
		GuildID:          "guild_123",
		VerifiedRoleID:   "role_verified_123",
		UnverifiedRoleID: "role_unverified_123",
		StaffRoleIDs:     []string{"role_staff_1"},
	}
	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	lockMgr := syncutil.NewUserLockManager()
	verifyHandler := verify.NewVerifyHandler(nil, cfg.VerifiedRoleID, cfg.UnverifiedRoleID, lockMgr)
	rrHandler := reaction_role.NewReactionRoleHandler(nil, silentLogger)
	memberHandler := member.NewMemberJoinHandler(cfg.GuildID, cfg.UnverifiedRoleID, silentLogger)
	resCache := cache.NewResourceCache(silentLogger)
	safewordHandler := safeword.NewSafewordHandler(cfg, nil, silentLogger)
	healthHandler := health.NewHealthHandler(cfg.StaffRoleIDs, nil, nil, lockMgr)
	versionHandler := versionhandler.NewVersionHandler()
	filterSvc := service.NewWordFilterService(nil, cfg.StaffRoleIDs, silentLogger)
	ticketSvc := service.NewTicketService(nil, cfg.StaffRoleIDs, silentLogger)
	filterHandler := filter.NewFilterHandler(filterSvc, ticketSvc, cfg, resCache, silentLogger)
	flashSvc := service.NewFlashDashService(nil, cfg.StaffRoleIDs, silentLogger)
	flashHandler := flash.NewFlashHandler(flashSvc, cfg, silentLogger)
	legalHandler := legal.NewLegalHandler(cfg)

	bot, err := NewBot(
		cfg,
		silentLogger,
		verifyHandler,
		rrHandler,
		memberHandler,
		safewordHandler,
		nil,
		healthHandler,
		versionHandler,
		filterHandler,
		flashHandler,
		legalHandler,
		nil,
		lockMgr,
		resCache,
	)
	if err != nil {
		t.Fatalf("failed to create bot: %v", err)
	}
	if bot == nil {
		t.Fatal("expected non-nil bot instance")
	}

	if bot.Cache() != resCache {
		t.Fatal("expected bot.Cache() to match provided cache")
	}

	// Verify routes registered
	if _, ok := bot.routes["health"]; !ok {
		t.Error("expected /health to be registered in bot.routes")
	}
	if _, ok := bot.routes["version"]; !ok {
		t.Error("expected /version to be registered in bot.routes")
	}
	if _, ok := bot.routes["filter"]; !ok {
		t.Error("expected /filter to be registered in bot.routes")
	}
	if _, ok := bot.routes["warnings"]; !ok {
		t.Error("expected /warnings to be registered in bot.routes")
	}
	if _, ok := bot.routes["flash"]; !ok {
		t.Error("expected /flash to be registered in bot.routes")
	}
	if _, ok := bot.routes["terms"]; !ok {
		t.Error("expected /terms to be registered in bot.routes")
	}
	if _, ok := bot.routes["privacy"]; !ok {
		t.Error("expected /privacy to be registered in bot.routes")
	}
	if bot.Session() == nil {
		t.Error("expected bot.Session() to return non-nil session")
	}

	idVerifySvc := service.NewIDVerificationService(nil, nil, nil, cfg.StaffRoleIDs, silentLogger)
	idVerifyHandler := id_verify.NewIDVerifyHandler(idVerifySvc, cfg, resCache, lockMgr, silentLogger)
	bot.SetIDVerifyHandler(idVerifyHandler)
	if _, ok := bot.routes["id-verify"]; !ok {
		t.Error("expected /id-verify to be registered in bot.routes")
	}

	// Test RegisterCommand
	cmd := &discordgo.ApplicationCommand{
		Name:        "custom-test",
		Description: "A test command",
	}
	called := false
	bot.RegisterCommand(cmd, func(s *discordgo.Session, i *discordgo.InteractionCreate) {
		called = true
	})

	// Test routing of registered command
	interaction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			Type: discordgo.InteractionApplicationCommand,
			Data: discordgo.ApplicationCommandInteractionData{
				Name: "custom-test",
			},
		},
	}
	bot.handleInteraction(bot.session, interaction)
	if !called {
		t.Fatal("expected registered command handler to be invoked")
	}

	// Test unhandled command
	unhandledInteraction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			Type: discordgo.InteractionApplicationCommand,
			Data: discordgo.ApplicationCommandInteractionData{
				Name: "non-existent-cmd",
			},
		},
	}
	bot.handleInteraction(bot.session, unhandledInteraction)

	// Test nil interaction
	bot.handleInteraction(bot.session, nil)
	bot.handleInteraction(bot.session, &discordgo.InteractionCreate{})

	// Test Component interaction logging
	bot.handleInteraction(bot.session, &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			Type: discordgo.InteractionMessageComponent,
			Data: discordgo.MessageComponentInteractionData{
				CustomID:      "test_button",
				ComponentType: discordgo.ButtonComponent,
			},
		},
	})

	// Test Modal Submit interaction logging
	bot.handleInteraction(bot.session, &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			Type: discordgo.InteractionModalSubmit,
			Data: discordgo.ModalSubmitInteractionData{
				CustomID: "test_modal",
			},
		},
	})
}

func TestBot_ResolveAppID(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{
		DiscordToken:     "mock_token",
		GuildID:          "guild_123",
		VerifiedRoleID:   "role_verified_123",
		UnverifiedRoleID: "role_unverified_123",
		StaffRoleIDs:     []string{"role_staff_1"},
	}
	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	bot, err := NewBot(cfg, silentLogger, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("failed to create bot: %v", err)
	}

	// 1. When session.State.User is populated
	bot.session.State.User = &discordgo.User{ID: "app_id_999", Username: "TestBot"}
	appID, err := bot.resolveAppID()
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if appID != "app_id_999" {
		t.Fatalf("expected app_id_999, got: %s", appID)
	}

	// 2. When session.State is nil
	bot.session.State = nil
	// Calling resolveAppID will attempt session.User("@me") which will fail with mock_token,
	// verifying that it does not panic with nil pointer dereference!
	_, err = bot.resolveAppID()
	if err == nil {
		t.Fatal("expected error with mock token, got nil")
	}
}

func TestBot_TicketInteractionRouting(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{
		DiscordToken:     "mock_token",
		GuildID:          "guild_123",
		VerifiedRoleID:   "role_verified_123",
		UnverifiedRoleID: "role_unverified_123",
		StaffRoleIDs:     []string{"role_staff_1"},
	}
	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	svc := ticket.NewTicketHandler(nil, cfg, nil, silentLogger)

	bot, err := NewBot(cfg, silentLogger, nil, nil, nil, nil, svc, nil, nil, nil, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("failed to create bot: %v", err)
	}

	// Verify /ticket was registered
	if _, exists := bot.routes["ticket"]; !exists {
		t.Fatal("expected /ticket command to be registered in bot.routes")
	}

	// Verify Component Interaction routing does not panic
	compInteraction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			Type: discordgo.InteractionMessageComponent,
			Data: discordgo.MessageComponentInteractionData{
				CustomID: "btn_ticket_create:invalid",
			},
		},
	}
	bot.handleInteraction(bot.session, compInteraction)

	// Verify Modal Submit interaction routing does not panic
	modalInteraction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			Type: discordgo.InteractionModalSubmit,
			Data: discordgo.ModalSubmitInteractionData{
				CustomID: "modal_ticket_close",
			},
		},
	}
	bot.handleInteraction(bot.session, modalInteraction)
}

func TestBot_QueueInteractionRouting(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{
		DiscordToken:     "mock_token",
		GuildID:          "guild_123",
		VerifiedRoleID:   "role_verified_123",
		UnverifiedRoleID: "role_unverified_123",
		StaffRoleIDs:     []string{"role_staff_1"},
	}
	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	cmdQueue := queue.NewCommandQueue(50, 2, silentLogger)
	defer cmdQueue.Stop(time.Second)

	bot, err := NewBot(cfg, silentLogger, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, cmdQueue, nil, nil)
	if err != nil {
		t.Fatalf("failed to create bot: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(1)

	bot.RegisterCommand(&discordgo.ApplicationCommand{Name: "queued-cmd"}, func(s *discordgo.Session, i *discordgo.InteractionCreate) {
		wg.Done()
	})

	interaction := &discordgo.InteractionCreate{
		Interaction: &discordgo.Interaction{
			ID:   "int_queued",
			Type: discordgo.InteractionApplicationCommand,
			Data: discordgo.ApplicationCommandInteractionData{
				Name: "queued-cmd",
			},
		},
	}

	bot.handleInteraction(bot.session, interaction)

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		// Succeeded in routing through worker queue
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for queued command to execute")
	}
}

func TestBot_AllRegisteredCommandsValidForDiscordAPI(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{
		DiscordToken:     "mock_token",
		GuildID:          "guild_123",
		VerifiedRoleID:   "role_verified_123",
		UnverifiedRoleID: "role_unverified_123",
		StaffRoleIDs:     []string{"role_staff_1"},
	}
	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	lockMgr := syncutil.NewUserLockManager()
	resCache := cache.NewResourceCache(silentLogger)

	bot, err := NewBot(
		cfg,
		silentLogger,
		verify.NewVerifyHandler(nil, cfg.VerifiedRoleID, cfg.UnverifiedRoleID, lockMgr),
		reaction_role.NewReactionRoleHandler(nil, silentLogger),
		member.NewMemberJoinHandler(cfg.GuildID, cfg.UnverifiedRoleID, silentLogger),
		safeword.NewSafewordHandler(cfg, nil, silentLogger),
		ticket.NewTicketHandler(nil, cfg, resCache, silentLogger),
		health.NewHealthHandler(cfg.StaffRoleIDs, nil, nil, lockMgr),
		versionhandler.NewVersionHandler(),
		filter.NewFilterHandler(nil, nil, cfg, resCache, silentLogger),
		flash.NewFlashHandler(nil, cfg, silentLogger),
		legal.NewLegalHandler(cfg),
		nil,
		lockMgr,
		resCache,
	)
	if err != nil {
		t.Fatalf("NewBot failed: %v", err)
	}
	bot.SetIDVerifyHandler(id_verify.NewIDVerifyHandler(nil, cfg, resCache, lockMgr, silentLogger))
	bot.SetTemplateHandler(template.NewTemplateHandler(nil, cfg, resCache, silentLogger))
	bot.SetSpoilerTTLHandler(spoiler_ttl.NewSpoilerTTLHandler(nil, cfg, silentLogger))
	bot.SetHoneypotHandler(honeypot.NewHoneypotHandler(nil, cfg, resCache, lockMgr, silentLogger))
	bot.SetQuoteHandler(quote.NewQuoteHandler(nil, cfg, resCache, silentLogger))
	bot.SetPointsHandler(points.NewPointsHandler(nil, cfg, resCache, silentLogger))
	bot.SetTempVoiceHandler(temp_voice.NewTempVoiceHandler(nil, cfg, lockMgr, silentLogger))
	bot.SetShameBoardHandler(shameboard.NewShameBoardHandler(nil, cfg, resCache, silentLogger))
	bot.SetChallengeHandler(challenge.NewChallengeHandler(nil, cfg, resCache, silentLogger))

	if _, ok := bot.routes["points"]; !ok {
		t.Fatal("expected /points route to be registered")
	}
	if _, ok := bot.routes["points-staff"]; !ok {
		t.Fatal("expected /points-staff route to be registered")
	}
	if _, ok := bot.routes["nsfw-channel"]; !ok {
		t.Fatal("expected /nsfw-channel route to be registered")
	}
	if _, ok := bot.routes["shameboard"]; !ok {
		t.Fatal("expected /shameboard route to be registered")
	}
	if _, ok := bot.routes["challenge"]; !ok {
		t.Fatal("expected /challenge route to be registered")
	}
	if _, ok := bot.routes["challenge-staff"]; !ok {
		t.Fatal("expected /challenge-staff route to be registered")
	}
	if _, ok := bot.routes["challenge-admin"]; !ok {
		t.Fatal("expected /challenge-admin route to be registered")
	}

	seenNames := make(map[string]bool)
	var validateOptions func(cmdName string, opts []*discordgo.ApplicationCommandOption)
	validateOptions = func(cmdName string, opts []*discordgo.ApplicationCommandOption) {
		if len(opts) > 25 {
			t.Errorf("command %q has %d options (Discord max 25)", cmdName, len(opts))
		}
		seenOptional := false
		for _, opt := range opts {
			if n := utf8.RuneCountInString(opt.Name); n < 1 || n > 32 {
				t.Errorf("command %q option %q name length %d out of bounds (1..32)", cmdName, opt.Name, n)
			}
			if opt.Name != strings.ToLower(opt.Name) {
				t.Errorf("command %q option %q must be lowercase", cmdName, opt.Name)
			}
			if d := utf8.RuneCountInString(opt.Description); d < 1 || d > 100 {
				t.Errorf("command %q option %q description length %d exceeds Discord limit (1..100): %q", cmdName, opt.Name, d, opt.Description)
			}
			if opt.Type != discordgo.ApplicationCommandOptionSubCommand && opt.Type != discordgo.ApplicationCommandOptionSubCommandGroup {
				if opt.Required && seenOptional {
					t.Errorf("command %q has required option %q after an optional option", cmdName, opt.Name)
				}
				if !opt.Required {
					seenOptional = true
				}
			}
			if len(opt.Choices) > 25 {
				t.Errorf("command %q option %q has %d choices (Discord max 25)", cmdName, opt.Name, len(opt.Choices))
			}
			for _, ch := range opt.Choices {
				if cn := utf8.RuneCountInString(ch.Name); cn < 1 || cn > 100 {
					t.Errorf("command %q option %q choice %q name length %d exceeds Discord limit (1..100)", cmdName, opt.Name, ch.Name, cn)
				}
			}
			if len(opt.Options) > 0 {
				validateOptions(cmdName+" "+opt.Name, opt.Options)
			}
		}
	}

	for _, cmd := range bot.registeredCmds {
		if seenNames[cmd.Name] {
			t.Errorf("duplicate command name registered: %q", cmd.Name)
		}
		seenNames[cmd.Name] = true

		if n := utf8.RuneCountInString(cmd.Name); n < 1 || n > 32 {
			t.Errorf("command %q name length %d out of bounds (1..32)", cmd.Name, n)
		}
		if cmd.Type == discordgo.MessageApplicationCommand || cmd.Type == discordgo.UserApplicationCommand {
			if cmd.Description != "" {
				t.Errorf("context menu command %q must have empty description, got %q", cmd.Name, cmd.Description)
			}
		} else {
			if cmd.Name != strings.ToLower(cmd.Name) {
				t.Errorf("slash command %q must be lowercase", cmd.Name)
			}
			if d := utf8.RuneCountInString(cmd.Description); d < 1 || d > 100 {
				t.Errorf("command %q description length %d exceeds Discord limit (1..100): %q", cmd.Name, d, cmd.Description)
			}
		}
		validateOptions(cmd.Name, cmd.Options)
	}
}
