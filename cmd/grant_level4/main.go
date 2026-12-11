package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/config"
	"syn/internal/discord/cache"
	"syn/internal/discord/handlers/points"
	"syn/internal/domain"
	"syn/internal/repository/postgres"
	"syn/internal/service"
	"syn/migrations"
)

func main() {
	actorFlag := flag.String("actor", "system_bootstrap_level4", "Audit actor ID recorded in points_audit_log")
	timeoutFlag := flag.Duration("timeout", 10*time.Minute, "Maximum execution duration for bootstrapping all verified members")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cfg, err := config.Load()
	if err != nil {
		logger.Error("failed to load configuration", "error", err)
		os.Exit(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeoutFlag)
	defer cancel()

	dbPool, err := postgres.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("failed to connect to PostgreSQL", "error", err)
		os.Exit(1)
	}
	defer dbPool.Close()

	if err := migrations.Run(ctx, dbPool, logger); err != nil {
		logger.Error("failed to apply database migrations", "error", err)
		os.Exit(1)
	}

	session, err := discordgo.New("Bot " + cfg.DiscordToken)
	if err != nil {
		logger.Error("failed to create Discord REST session", "error", err)
		os.Exit(1)
	}
	session.Client.Timeout = 15 * time.Second
	session.MaxRestRetries = 3

	auditRepo := postgres.NewAuditRepo(dbPool)
	verifyRepo := postgres.NewVerificationRepo(dbPool)
	pointsRepo := postgres.NewPointsRepo(dbPool)

	pointsSvc := service.NewPointsService(pointsRepo, auditRepo, logger)
	idVerifyGateRole := cfg.IDVerifiedRoleID
	if idVerifyGateRole == "" {
		idVerifyGateRole = cfg.VerifiedRoleID
	}
	pointsSvc.SetVerificationGate(verifyRepo, idVerifyGateRole)

	if err := pointsSvc.Init(ctx, session, domain.PointsConfig{
		GuildID:      cfg.GuildID,
		ChannelID:    cfg.PointsChannelID,
		LogChannelID: cfg.PointsLogChannelID,
		Level1RoleID: cfg.Level1RoleID,
		Level2RoleID: cfg.Level2RoleID,
		Level3RoleID: cfg.Level3RoleID,
		Level4RoleID: cfg.Level4RoleID,
	}); err != nil {
		logger.Error("failed to initialize community points service", "error", err)
		os.Exit(1)
	}

	resCache := cache.NewResourceCache(logger)
	pointsHandler := points.NewPointsHandler(pointsSvc, cfg, resCache, logger)

	logger.Info("starting one-off Level 4 bootstrap for all current 18+ Verified members",
		"guild_id", cfg.GuildID,
		"target_points", domain.PointsThresholdLevel4,
		"target_level", "Level 4 — The Inner Circle",
	)

	upgradedCount, err := pointsHandler.BootstrapAllVerifiedMembersToLevel4(ctx, session, cfg.GuildID, *actorFlag)
	if err != nil {
		logger.Error("Level 4 bootstrap finished with error", "upgraded_count", upgradedCount, "error", err)
		os.Exit(1)
	}

	pCfg := pointsSvc.Config()
	fmt.Printf(
		"\n================================================================================\n"+
			" 👑 KINK UTOPIA — LEVEL 4 BOOTSTRAP COMPLETE\n"+
			"================================================================================\n"+
			" • Guild ID:                  %s\n"+
			" • Upgraded Verified Members: %d\n"+
			" • Points Granted To:         600+ Points\n"+
			" • Level 1 Role ID:           %s\n"+
			" • Level 2 Role ID:           %s\n"+
			" • Level 3 Role ID:           %s\n"+
			" • Level 4 Role ID:           %s\n"+
			"================================================================================\n",
		cfg.GuildID,
		upgradedCount,
		pCfg.Level1RoleID,
		pCfg.Level2RoleID,
		pCfg.Level3RoleID,
		pCfg.Level4RoleID,
	)
}
