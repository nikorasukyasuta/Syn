package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"syn/internal/config"
	"syn/internal/discord"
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
	"syn/internal/domain"
	"syn/internal/logging"
	"syn/internal/repository/postgres"
	"syn/internal/service"
	"syn/internal/storage"
	"syn/internal/telemetry"
	"syn/internal/web"
	"syn/migrations"
)

func main() {
	// 0. Parse optional CLI flags for local development vs production mode
	devFlag := flag.Bool("dev", false, "Run bot in local development mode (forbidden on EC2 instances)")
	envFlag := flag.String("env", "", "Explicit runtime environment ('production' or 'development')")
	flag.Parse()

	if *devFlag {
		_ = os.Setenv("APP_ENV", config.EnvironmentDevelopment)
	} else if *envFlag != "" {
		_ = os.Setenv("APP_ENV", *envFlag)
	}

	// Maximize Go runtime concurrency across all available CPU cores (EC2 2-Core Instance)
	numCPUs := runtime.NumCPU()
	runtime.GOMAXPROCS(numCPUs)

	// 1. Load and validate configuration (includes EC2 host guard for development mode)
	cfg, err := config.Load()
	if err != nil {
		fallbackLogger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
		fallbackLogger.Error("configuration validation failed", "error", err)
		os.Exit(1)
	}

	// 2. Initialize Enterprise Logging Suite with Rotating File Log & Stdout Tee
	logger, logCloser, err := logging.Setup(logging.Config{
		Level:        cfg.LogLevel,
		Format:       cfg.LogFormat,
		FilePath:     cfg.LogFilePath,
		MaxSizeMB:    cfg.LogMaxSizeMB,
		MaxBackups:   cfg.LogMaxBackups,
		MaxAgeDays:   cfg.LogMaxAgeDays,
		EnableStdout: true,
		EnableFile:   true,
	})
	if err != nil {
		fallbackLogger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
		fallbackLogger.Error("failed to initialize logging suite", "error", err)
		os.Exit(1)
	}
	if logCloser != nil {
		defer logCloser.Close()
	}

	logger.Info("configuration loaded successfully",
		"environment", cfg.Environment,
		"log_level", cfg.LogLevel,
		"log_file", cfg.LogFilePath,
		"guild_id", cfg.GuildID,
		"ids_file", cfg.IDsFilePath,
		"server_template_path", cfg.ServerTemplatePath,
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 3. Initialize PostgreSQL Connection Pool with 30s timeout to survive container cold starts
	dbCtx, dbCancel := context.WithTimeout(ctx, 30*time.Second)
	defer dbCancel()

	dbPool, err := postgres.NewPool(dbCtx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("failed to initialize database pool", "error", err)
		os.Exit(1)
	}
	defer dbPool.Close()
	logger.Info("postgresql connection pool established")

	// Run embedded database schema migrations on startup
	if err := migrations.Run(dbCtx, dbPool, logger); err != nil {
		logger.Error("failed to apply database migrations", "error", err)
		os.Exit(1)
	}

	// 4. Wire Clean Architecture Layers (Repository -> Service -> Handlers/Cache -> Bot)
	auditRepo := postgres.NewAuditRepo(dbPool)
	verifyRepo := postgres.NewVerificationRepo(dbPool)

	// Fine-grained per-user lock manager to serialize concurrent state/role changes per user
	lockMgr := syncutil.NewUserLockManager()

	// High-throughput asynchronous command queue (worker pool sized to match host cores)
	workerCount := numCPUs * 2
	if workerCount < 4 {
		workerCount = 4
	}
	cmdQueue := queue.NewCommandQueue(1024, workerCount, logger)

	verifySvc := service.NewVerificationService(verifyRepo, auditRepo, cfg.IDVerifyReviewerRoleIDs(), logger)
	verifyHandler := verify.NewVerifyHandler(verifySvc, cfg.IDVerifiedRoleID, cfg.UnverifiedRoleID, lockMgr, logger)

	assetStore, err := storage.NewLocalAssetStore(cfg.AssetsDir)
	if err != nil {
		logger.Error("failed to initialize EC2 local asset store", "error", err, "dir", cfg.AssetsDir)
		os.Exit(1)
	}

	rrRepo := postgres.NewReactionRoleRepo(dbPool)
	rrSvc := service.NewReactionRoleService(rrRepo, verifyRepo, auditRepo, assetStore, cfg.TicketStaffRoleIDs(), cfg.IDVerifiedRoleID, logger)
	rrSvc.AddProtectedRoles(cfg.IDVerifiedRoleID, cfg.UnverifiedRoleID, cfg.SpammerRoleID)
	rrSvc.AddProtectedRoles(cfg.AllConfiguredLevelRoleIDs()...)
	rrHandler := reaction_role.NewReactionRoleHandler(rrSvc, logger)
	rrHandler.SetLockManager(lockMgr)
	rrHandler.SetDMRoles(cfg.JoinAskToDMRoleID, cfg.AskToDMRoleID, cfg.DMsOpenRoleID, cfg.DMsClosedRoleID)

	// Dynamic Resource Cache for roles and channels
	resCache := cache.NewResourceCache(logger)

	// Automatic Member Join Handler for granting unverified role and Join "Ask To DM" role
	memberHandler := member.NewMemberJoinHandler(cfg.GuildID, cfg.UnverifiedRoleID, logger)
	memberHandler.SetJoinAskToDMRole(cfg.JoinAskToDMRoleID)
	memberHandler.SetLockManager(lockMgr)
	memberHandler.SetWelcome(cfg.WelcomeChannelID, cfg.RolesChannelID, resCache)

	// Safeword / RED Alert Handler
	safewordHandler := safeword.NewSafewordHandler(cfg, auditRepo, logger)

	// Support & Verification Ticket System (strictly gated to Server Staff — excludes Server Helpers & ID Checkers)
	ticketRepo := postgres.NewTicketRepo(dbPool)
	ticketSvc := service.NewTicketService(ticketRepo, cfg.TicketStaffRoleIDs(), logger)
	ticketHandler := ticket.NewTicketHandler(ticketSvc, cfg, resCache, logger)

	// Health and Infrastructure Diagnostics Handler (Public nominal, Staff deep diagnostics)
	healthHandler := health.NewHealthHandler(cfg.TicketStaffRoleIDs(), dbPool, cmdQueue, lockMgr)

	// System Resource Telemetry Cache & Periodic JSONL Metrics Flusher (for graphing & monitoring)
	telemetryMonitor, err := telemetry.NewMonitor(
		telemetry.Config{
			FilePath:       cfg.MetricsLogPath,
			SampleInterval: time.Duration(cfg.MetricsSampleIntervalSec) * time.Second,
			FlushInterval:  time.Duration(cfg.MetricsFlushIntervalSec) * time.Second,
		},
		telemetry.NewPGXPoolStatsProvider(dbPool),
		telemetry.NewCommandQueueStatsProvider(cmdQueue),
		lockMgr,
		logger,
	)
	if err != nil {
		logger.Warn("failed to initialize system resource telemetry monitor; continuing without file flush", "error", err)
	} else {
		telemetryMonitor.Start()
		healthHandler.SetTelemetryMonitor(telemetryMonitor)
	}

	// Bot Versioning and GitHub Source Tracking Handler
	versionHandler := versionhandler.NewVersionHandler(versionhandler.WithVersionConfig(cfg, logger))

	// Automated Word Filter and Moderation Warnings
	warningRepo := postgres.NewWarningRepo(dbPool)
	filterSvc := service.NewWordFilterService(warningRepo, cfg.TicketStaffRoleIDs(), logger)
	if err := filterSvc.LoadAll(cfg.FiltersDir); err != nil {
		logger.Warn("filter service initial load completed with warning", "error", err, "dir", cfg.FiltersDir)
	}
	filterHandler := filter.NewFilterHandler(filterSvc, ticketSvc, cfg, resCache, logger)

	// Shame Board for Moderation Warning Transparency (shamed-user apologies & mod/admin removal)
	shameBoardRepo := postgres.NewShameBoardRepo(dbPool)
	shameBoardSvc := service.NewShameBoardService(shameBoardRepo, auditRepo, cfg.TicketStaffRoleIDs(), logger)
	shameBoardHandler := shameboard.NewShameBoardHandler(shameBoardSvc, cfg, resCache, logger)
	filterHandler.SetOnWarningRecorded(shameBoardHandler.PostWarningToShameBoard)

	// Flash and Dash Ephemeral Photo Channels (30-minute default timer)
	flashRepo := postgres.NewFlashRepo(dbPool)
	flashSvc := service.NewFlashDashService(flashRepo, cfg.TicketStaffRoleIDs(), logger)
	flashHandler := flash.NewFlashHandler(flashSvc, cfg, logger)

	// User-Configured Spoilered Photo TTL Auto-Deletion (30m to 14d, available to all members)
	spoilerTTLRepo := postgres.NewSpoilerTTLRepo(dbPool)
	spoilerTTLSvc := service.NewSpoilerTTLService(spoilerTTLRepo, flashSvc, logger)
	spoilerTTLHandler := spoiler_ttl.NewSpoilerTTLHandler(spoilerTTLSvc, cfg, logger)
	flashHandler.SetSpoilerTTLService(spoilerTTLSvc)

	// Legal and Privacy Command Handlers
	legalHandler := legal.NewLegalHandler(cfg)

	// Dedicated 18+ ID Verification Flow (accessible to Server Staff, Server Helpers & ID Checkers)
	idVerifyRepo := postgres.NewIDVerificationRepo(dbPool)
	idVerifySvc := service.NewIDVerificationService(idVerifyRepo, verifyRepo, auditRepo, cfg.IDVerifyReviewerRoleIDs(), logger)
	idVerifyHandler := id_verify.NewIDVerifyHandler(idVerifySvc, cfg, resCache, lockMgr, logger)
	verifyHandler.SetWelcomeConfig(resCache, cfg.RolesChannelID)
	verifyHandler.SetOnTicketComplete(idVerifyHandler.CompletePendingTicketFromVerifyCommand)
	idVerifyHandler.SetVerifyHandler(verifyHandler)

	// Administrator-Only Server Template Export & Development Server Apply Suite
	templateSvc := service.NewServerTemplateService(logger)
	templateHandler := template.NewTemplateHandler(templateSvc, cfg, resCache, logger)

	// Honeypot Spam-Trap Channel & 3-Day Spammer Quarantine System
	honeypotRepo := postgres.NewHoneypotRepo(dbPool)
	honeypotSvc := service.NewHoneypotService(honeypotRepo, auditRepo, logger)
	honeypotHandler := honeypot.NewHoneypotHandler(honeypotSvc, cfg, resCache, lockMgr, logger)
	memberHandler.SetHoneypotService(honeypotSvc)

	// Quote Hall of Fame Feature for Questionable Quotes
	quoteRepo := postgres.NewQuoteRepo(dbPool)
	quoteSvc := service.NewQuoteService(quoteRepo, auditRepo, logger)
	quoteHandler := quote.NewQuoteHandler(quoteSvc, cfg, resCache, logger)

	// Level 4 (The Inner Circle) Temporary & Private Lockable Voice Channels (owner-managed, auto-deleted when empty)
	tempVoiceRepo := postgres.NewTempVoiceRepo(dbPool)
	tempVoiceSvc := service.NewTempVoiceService(tempVoiceRepo, cfg.TempVoiceLevelRoleIDs(), logger)
	tempVoiceHandler := temp_voice.NewTempVoiceHandler(tempVoiceSvc, cfg, lockMgr, logger)

	// Kink Utopia — Community Points & Level System (4 levels, automatic daily check-in, staff awards, audit logs)
	pointsRepo := postgres.NewPointsRepo(dbPool)
	pointsSvc := service.NewPointsService(pointsRepo, auditRepo, logger)
	idVerifyGateRole := cfg.IDVerifiedRoleID
	if idVerifyGateRole == "" {
		idVerifyGateRole = cfg.VerifiedRoleID
	}
	pointsSvc.SetVerificationGate(verifyRepo, idVerifyGateRole)
	pointsHandler := points.NewPointsHandler(pointsSvc, cfg, resCache, logger)
	pointsHandler.SetOnRolesRefreshed(func(allLevelRoleIDs []string, level4RoleID string) {
		rrSvc.AddProtectedRoles(allLevelRoleIDs...)
		if level4RoleID != "" {
			tempVoiceSvc.AddLevelRoleIDs(level4RoleID)
		}
	})
	memberHandler.SetPointsService(pointsSvc)
	verifyHandler.SetPointsService(pointsSvc)
	idVerifyHandler.SetPointsService(pointsSvc)

	// Monthly Tasking Challenge (e.g. January 30-Day Tasking Challenge with scheduled daily photos,
	// discussion threads, indefinite Staff Approve/Deny buttons, +5 pts/day, +50 bonus & Completion Role)
	challengeRepo := postgres.NewChallengeRepo(dbPool)
	challengeSvc := service.NewChallengeService(challengeRepo, pointsSvc, auditRepo, cfg.TicketStaffRoleIDs(), cfg.ChallengesAssetsDir, logger)
	challengeHandler := challenge.NewChallengeHandler(challengeSvc, cfg, resCache, logger)
	challengeHandler.SetOnRoleProtect(func(roleID string) {
		rrSvc.AddProtectedRoles(roleID)
	})

	// Public Web Server for Terms, Privacy Policy, Health, and Time-Series Metrics
	webServer := web.NewServer(cfg.WebPort, logger)
	if telemetryMonitor != nil {
		webServer.SetTelemetryMonitor(telemetryMonitor)
	}
	go func() {
		if err := webServer.Start(); err != nil {
			logger.Error("web server stopped with error", "error", err)
		}
	}()

	bot, err := discord.NewBot(
		cfg,
		logger,
		verifyHandler,
		rrHandler,
		memberHandler,
		safewordHandler,
		ticketHandler,
		healthHandler,
		versionHandler,
		filterHandler,
		flashHandler,
		legalHandler,
		cmdQueue,
		lockMgr,
		resCache,
	)
	if err != nil {
		logger.Error("failed to initialize discord bot", "error", err)
		os.Exit(1)
	}
	bot.SetIDVerifyHandler(idVerifyHandler)
	bot.SetTemplateHandler(templateHandler)
	bot.SetSpoilerTTLHandler(spoilerTTLHandler)
	bot.SetHoneypotHandler(honeypotHandler)
	bot.SetQuoteHandler(quoteHandler)
	bot.SetPointsHandler(pointsHandler)
	bot.SetShameBoardHandler(shameBoardHandler)
	bot.SetChallengeHandler(challengeHandler)
	if cfg.TempVCCreateChannelID != "" {
		if !tempVoiceSvc.LevelGateConfigured() {
			logger.Warn("temp voice enabled without level_4_role_id/level_role_ids; only Server Owners can create temporary voice channels until Level 4 role is resolved")
		}
		bot.SetTempVoiceHandler(tempVoiceHandler)
	}

	// Initialize Honeypot Spam-Trap service before Start so active quarantines are loaded prior to member sweep
	if err := honeypotSvc.Init(ctx, bot.Session(), cfg.GuildID, cfg.HoneypotChannelID, cfg.SpammerRoleID); err != nil {
		logger.Warn("failed to initialize honeypot service", "error", err)
	}

	// Initialize Quote Hall of Fame service (restores winning custom status presence and begins weekly rollover worker)
	if err := quoteSvc.Init(ctx, bot.Session(), cfg.GuildID, cfg.QuoteChannelID); err != nil {
		logger.Warn("failed to initialize quote hall of fame service", "error", err)
	}

	// Initialize Shame Board service (restores persisted Shame Board channel or falls back to config)
	if err := shameBoardSvc.Init(ctx, cfg.GuildID, cfg.ShameBoardChannelID); err != nil {
		logger.Warn("failed to initialize shame board service", "error", err)
	}

	// Initialize Monthly Tasking Challenge service (restores active challenge and protects completion role)
	if err := challengeSvc.Init(ctx, cfg.GuildID); err != nil {
		logger.Warn("failed to initialize tasking challenge service", "error", err)
	} else if activeCh, cErr := challengeSvc.GetChallenge(ctx, cfg.GuildID); cErr == nil && activeCh != nil && activeCh.CompletionRoleID != "" {
		rrSvc.AddProtectedRoles(activeCh.CompletionRoleID)
	}

	// Initialize Community Points & Level service
	if err := pointsSvc.Init(ctx, bot.Session(), domain.PointsConfig{
		GuildID:      cfg.GuildID,
		ChannelID:    cfg.PointsChannelID,
		LogChannelID: cfg.PointsLogChannelID,
		Level1RoleID: cfg.Level1RoleID,
		Level2RoleID: cfg.Level2RoleID,
		Level3RoleID: cfg.Level3RoleID,
		Level4RoleID: cfg.Level4RoleID,
	}); err != nil {
		logger.Warn("failed to initialize community points service", "error", err)
	}

	// 5. Start the Bot
	if err := bot.Start(); err != nil {
		logger.Error("failed to start discord bot", "error", err)
		os.Exit(1)
	}

	// Initialize Flash and Dash service (warm load channels and resume pending deletion timers)
	if err := flashSvc.Init(ctx, bot.Session(), cfg.GuildID); err != nil {
		logger.Warn("failed to initialize flash and dash service", "error", err)
	}

	// Initialize Spoilered Photo TTL service (warm load user TTLs and resume pending deletion timers)
	if err := spoilerTTLSvc.Init(ctx, bot.Session(), cfg.GuildID); err != nil {
		logger.Warn("failed to initialize spoiler ttl service", "error", err)
	}

	// Start the Monthly Tasking Challenge daily scheduler worker
	challengeHandler.StartScheduler(ctx, bot.Session(), cfg.GuildID)

	// Restore temporary voice channels and start the empty-channel cleanup sweep
	if cfg.TempVCCreateChannelID != "" {
		if err := tempVoiceHandler.Init(ctx, bot.Session(), cfg.GuildID); err != nil {
			logger.Warn("failed to initialize temporary voice channels", "error", err)
		}
	}

	// Automatically provision or sync the read-only Ticket Creation Hub channel and its per-type posts.
	// In local development mode, skip if TicketCategoryID is not yet populated (until /template-apply runs).
	if !cfg.IsDevelopment() || cfg.TicketCategoryID != "" {
		go func() {
			hubCtx, hubCancel := context.WithTimeout(ctx, 15*time.Second)
			defer hubCancel()
			if hubChID, err := ticketHandler.EnsureTicketHub(hubCtx, bot.Session(), cfg.GuildID); err != nil {
				logger.Warn("failed to auto-sync ticket creation hub on startup", "error", err)
			} else {
				logger.Info("ticket creation hub synchronized", "channel_id", hubChID)
			}
		}()
	} else {
		logger.Info("development mode: skipping startup ticket hub auto-provisioning until /template-apply populates ticket_category_id")
	}

	// Automatically post an embedded update announcement in the server's announcement channel
	// whenever a new version has not yet been announced.
	go func() {
		if chID, posted, err := versionHandler.EnsureUpdateAnnouncement(bot.Session(), cfg.GuildID); err != nil {
			logger.Warn("failed to check or post bot update announcement on startup", "error", err)
		} else if posted {
			logger.Info("posted bot update announcement to announcement channel", "channel_id", chID)
		} else {
			logger.Info("bot update announcement for current version already present", "channel_id", chID)
		}
	}()

	// Automatically provision or sync the Honeypot spam-trap channel, Spammer role, and blatant warning notice.
	go func() {
		hpCtx, hpCancel := context.WithTimeout(ctx, 20*time.Second)
		defer hpCancel()
		if chID, roleID, _, err := honeypotHandler.EnsureHoneypot(hpCtx, bot.Session(), cfg.GuildID, ""); err != nil {
			logger.Warn("failed to auto-sync honeypot spam trap on startup", "error", err)
		} else {
			rrSvc.AddProtectedRoles(roleID)
			logger.Info("honeypot spam trap synchronized", "channel_id", chID, "spammer_role_id", roleID)
		}
	}()

	// Automatically synchronize Kink Utopia Level 1–4 roles and post/update the Community Points & Level guide
	// when a guide channel is configured or discovered, then start the 14-day perk maintenance sweep worker.
	go func() {
		ptsCtx, ptsCancel := context.WithTimeout(ctx, 20*time.Second)
		defer ptsCancel()
		if chID, msgID, err := pointsHandler.EnsurePointsSetup(ptsCtx, bot.Session(), cfg.GuildID, "", "", true); err != nil {
			if err != domain.ErrPointsChannelNotConfigured {
				logger.Warn("failed to auto-sync community points & level system on startup", "error", err)
			}
		} else {
			logger.Info("community points & level system synchronized", "channel_id", chID, "guide_message_id", msgID)
		}

		sweepCtx, sweepCancel := context.WithTimeout(ctx, 2*time.Minute)
		if paused, err := pointsSvc.SweepInactiveMemberPerks(sweepCtx, cfg.GuildID); err != nil {
			logger.Warn("startup 14-day community points inactivity sweep failed", "error", err)
		} else if paused > 0 {
			logger.Info("startup 14-day community points inactivity sweep completed", "paused_members", paused)
		}
		sweepCancel()

		pointsSvc.StartInactivitySweepWorker(ctx, cfg.GuildID, 6*time.Hour)
	}()

	// 6. Block until OS termination signal (Docker stop / EC2 reboot)
	stopChan := make(chan os.Signal, 1)
	signal.Notify(stopChan, os.Interrupt, syscall.SIGTERM)
	sig := <-stopChan

	logger.Info("received shutdown signal, initiating graceful shutdown", "signal", sig.String())

	// Allow up to 10 seconds for in-flight database transactions and web requests to complete
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()

	if telemetryMonitor != nil {
		if err := telemetryMonitor.Stop(); err != nil {
			logger.ErrorContext(shutdownCtx, "error stopping telemetry monitor", "error", err)
		}
	}

	if err := webServer.Shutdown(shutdownCtx); err != nil {
		logger.ErrorContext(shutdownCtx, "error shutting down web server", "error", err)
	}

	if err := bot.Stop(); err != nil {
		logger.ErrorContext(shutdownCtx, "error closing discord session", "error", err)
	}

	logger.Info("shutdown complete")
}
