package discord

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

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
	"syn/internal/discord/handlers/template"
	"syn/internal/discord/handlers/temp_voice"
	"syn/internal/discord/handlers/ticket"
	"syn/internal/discord/handlers/verify"
	versionhandler "syn/internal/discord/handlers/version"
	"syn/internal/discord/queue"
	"syn/internal/discord/ratelimit"
	"syn/internal/discord/syncutil"
)

// Bot encapsulates the Discord session, command router, resource cache, and lifecycle management.
type Bot struct {
	session           *discordgo.Session
	cfg               *config.Config
	logger            *slog.Logger
	routes            map[string]InteractionHandlerFunc
	registeredCmds    []*discordgo.ApplicationCommand
	rrHandler         *reaction_role.ReactionRoleHandler
	memberHandler     *member.MemberJoinHandler
	safewordHandler   *safeword.SafewordHandler
	ticketHandler     *ticket.TicketHandler
	healthHandler     *health.HealthHandler
	versionHandler    *versionhandler.VersionHandler
	filterHandler     *filter.FilterHandler
	flashHandler      *flash.FlashHandler
	legalHandler      *legal.LegalHandler
	idVerifyHandler   *id_verify.IDVerifyHandler
	templateHandler   *template.TemplateHandler
	spoilerTTLHandler *spoiler_ttl.SpoilerTTLHandler
	honeypotHandler   *honeypot.HoneypotHandler
	quoteHandler      *quote.QuoteHandler
	pointsHandler     *points.PointsHandler
	tempVoiceHandler  *temp_voice.TempVoiceHandler
	shameBoardHandler *shameboard.ShameBoardHandler
	challengeHandler  *challenge.ChallengeHandler
	cmdQueue          *queue.CommandQueue
	lockMgr           *syncutil.UserLockManager
	rateLimiter       *ratelimit.UserRateLimiter
	cache             *cache.ResourceCache
}

// NewBot creates and configures a new Discord Bot instance with security intents,
// dynamic resource caching, automatic member role management, and slash command routing.
func NewBot(
	cfg *config.Config,
	logger *slog.Logger,
	verifyHandler *verify.VerifyHandler,
	rrHandler *reaction_role.ReactionRoleHandler,
	memberHandler *member.MemberJoinHandler,
	safewordHandler *safeword.SafewordHandler,
	ticketHandler *ticket.TicketHandler,
	healthHandler *health.HealthHandler,
	versionHandler *versionhandler.VersionHandler,
	filterHandler *filter.FilterHandler,
	flashHandler *flash.FlashHandler,
	legalHandler *legal.LegalHandler,
	cmdQueue *queue.CommandQueue,
	lockMgr *syncutil.UserLockManager,
	resCache *cache.ResourceCache,
) (*Bot, error) {
	session, err := discordgo.New("Bot " + cfg.DiscordToken)
	if err != nil {
		return nil, fmt.Errorf("creating discord session: %w", err)
	}

	// Configure HTTP client timeouts and retry backoff to avoid hanging connections
	session.Client.Timeout = 15 * time.Second
	session.MaxRestRetries = 3

	// Subscribe to Guilds, Members, Reactions, and Message Content for Word Filtering
	session.Identify.Intents = discordgo.IntentsGuilds |
		discordgo.IntentsGuildMembers |
		discordgo.IntentsGuildMessageReactions |
		discordgo.IntentsGuildMessages |
		discordgo.IntentsGuildVoiceStates |
		discordgo.IntentsMessageContent

	// In-memory token bucket rate limiter: burst of 5 commands, refilling 1 per second
	rateLimiter := ratelimit.NewUserRateLimiter(5, time.Second, 5*time.Minute)

	b := &Bot{
		session:         session,
		cfg:             cfg,
		logger:          logger,
		routes:          make(map[string]InteractionHandlerFunc),
		rrHandler:       rrHandler,
		memberHandler:   memberHandler,
		safewordHandler: safewordHandler,
		ticketHandler:   ticketHandler,
		healthHandler:   healthHandler,
		versionHandler:  versionHandler,
		filterHandler:   filterHandler,
		flashHandler:    flashHandler,
		legalHandler:    legalHandler,
		cmdQueue:        cmdQueue,
		lockMgr:         lockMgr,
		rateLimiter:     rateLimiter,
		cache:           resCache,
	}

	// 1. Register /verify-member (Server Staff, Server Helpers & ID Checkers)
	if verifyHandler != nil {
		b.RegisterCommand(
			verify.VerifyCommandDefinition(),
			b.wrapRolesHandler(verifyHandler.HandleVerifyCommand, b.cfg.IDVerifyReviewerRoleIDs(), false),
		)
	}

	// 2. Register /reaction-panel (Staff & Server Helpers Only)
	if rrHandler != nil {
		b.RegisterCommand(
			reaction_role.ReactionRoleCommandDefinition(),
			b.wrapHandler(rrHandler.HandlePanelCommand, true, false),
		)
		session.AddHandler(rrHandler.HandleReactionAdd)
		session.AddHandler(rrHandler.HandleReactionRemove)
	}

	// 3. Bind Automatic Member Join Handler (assigns Unverified role)
	if memberHandler != nil {
		session.AddHandler(memberHandler.HandleGuildMemberAdd)
	}

	// 4. Register Safeword / RED Alert Handlers
	if safewordHandler != nil {
		// /red is public to ALL server members and exempt from command rate limiting
		b.RegisterCommand(
			safeword.RedCommandDefinition(),
			b.wrapHandler(safewordHandler.HandleRedCommand, false, true),
		)
		// /clear-slowmode is Staff & Server Helpers Only
		b.RegisterCommand(
			safeword.ClearSlowmodeCommandDefinition(),
			b.wrapHandler(safewordHandler.HandleClearSlowmodeCommand, true, false),
		)
		// Listen for 🛑 reaction trigger on any message
		session.AddHandler(safewordHandler.HandleReactionAdd)
	}

	// 5. Register /ticket (All Users for open/close; Staff for panel) and /owner-thread (Server Owners Only)
	if ticketHandler != nil {
		b.RegisterCommand(
			ticket.TicketCommandDefinition(),
			b.wrapHandler(ticketHandler.HandleTicketCommand, false, false),
		)
		b.RegisterCommand(
			ticket.OwnerThreadCommandDefinition(),
			b.wrapHandler(ticketHandler.HandleOwnerThreadCommand, false, false),
		)
	}

	// 6. Register /health (Public nominal status; Staff full infrastructure diagnostics)
	if healthHandler != nil {
		b.RegisterCommand(
			health.HealthCommandDefinition(),
			b.wrapHandler(healthHandler.HandleHealthCommand, false, false),
		)
	}

	// 7. Register /version (Public bot version, update changelog, and GitHub source link)
	// and /announce-update (Staff command to post embedded update announcement)
	if versionHandler != nil {
		b.RegisterCommand(
			versionhandler.VersionCommandDefinition(),
			b.wrapHandler(versionHandler.HandleVersionCommand, false, false),
		)
		b.RegisterCommand(
			versionhandler.AnnounceUpdateCommandDefinition(),
			b.wrapHandler(versionHandler.HandleAnnounceUpdateCommand, true, false),
		)
	}

	// 8. Register Word Filter and Moderation Warnings Handlers
	if filterHandler != nil {
		b.RegisterCommand(
			filter.FilterCommandDefinition(),
			b.wrapHandler(filterHandler.HandleFilterCommand, true, false),
		)
		b.RegisterCommand(
			filter.WarningsCommandDefinition(),
			b.wrapModeratorHandler(filterHandler.HandleWarningsCommand),
		)
		b.RegisterCommand(
			filter.WarnCommandDefinition(),
			b.wrapModeratorHandler(filterHandler.HandleWarnCommand),
		)
		session.AddHandler(filterHandler.HandleMessageCreate)
	}

	// 9. Register Flash & Dash Photo Channels (Staff for config; public message interceptor)
	if flashHandler != nil {
		b.RegisterCommand(
			flash.FlashCommandDefinition(),
			b.wrapHandler(flashHandler.HandleFlashCommand, true, false),
		)
		session.AddHandler(flashHandler.HandleMessageCreate)
	}

	// 10. Register Legal & Privacy Slash Commands (Public Ephemeral)
	if legalHandler != nil {
		b.RegisterCommand(
			legal.TermsCommandDefinition(),
			b.wrapHandler(legalHandler.HandleTermsCommand, false, false),
		)
		b.RegisterCommand(
			legal.PrivacyCommandDefinition(),
			b.wrapHandler(legalHandler.HandlePrivacyCommand, false, false),
		)
	}

	// 11. Bind Real-time Resource Cache Listeners (dynamically syncs Role & Channel mutations)
	if resCache != nil {
		session.AddHandler(resCache.HandleGuildRoleCreate)
		session.AddHandler(resCache.HandleGuildRoleUpdate)
		session.AddHandler(resCache.HandleGuildRoleDelete)
		session.AddHandler(resCache.HandleChannelCreate)
		session.AddHandler(resCache.HandleChannelUpdate)
		session.AddHandler(resCache.HandleChannelDelete)
	}

	// 7. Slash Command Router & Lifecycle Events
	session.AddHandler(b.handleInteraction)

	session.AddHandler(func(s *discordgo.Session, r *discordgo.Ready) {
		logger.Info("discord websocket connected", "bot_user", r.User.Username, "guild_id", cfg.GuildID)
	})

	return b, nil
}

// Cache returns the dynamic server resource cache.
func (b *Bot) Cache() *cache.ResourceCache {
	return b.cache
}

// Session returns the underlying DiscordGo session.
func (b *Bot) Session() *discordgo.Session {
	return b.session
}

// RegisterCommand binds a slash command definition to its middleware-wrapped handler.
func (b *Bot) RegisterCommand(cmd *discordgo.ApplicationCommand, handler InteractionHandlerFunc) {
	b.routes[cmd.Name] = handler
	b.registeredCmds = append(b.registeredCmds, cmd)
}

// SetIDVerifyHandler registers the dedicated 18+ ID Verification command suite
// (accessible to Server Staff, Server Helpers, and ID Checkers) and binds its component and modal handlers.
func (b *Bot) SetIDVerifyHandler(h *id_verify.IDVerifyHandler) {
	b.idVerifyHandler = h
	if h != nil {
		b.RegisterCommand(
			id_verify.IDVerifyCommandDefinition(),
			b.wrapRolesHandler(h.HandleIDVerifyCommand, b.cfg.IDVerifyReviewerRoleIDs(), false),
		)
	}
}

// SetSpoilerTTLHandler registers the public /privacy-mode command, component interaction handler,
// and automatic spoilered photo TTL message listener.
func (b *Bot) SetSpoilerTTLHandler(h *spoiler_ttl.SpoilerTTLHandler) {
	b.spoilerTTLHandler = h
	if h != nil {
		wrapped := b.wrapHandler(h.HandleSpoilerTTLCommand, false, false)
		b.RegisterCommand(
			spoiler_ttl.SpoilerTTLCommandDefinition(),
			wrapped,
		)
		b.routes["spoiler-ttl"] = wrapped
		b.session.AddHandler(h.HandleMessageCreate)
	}
}

// SetHoneypotHandler registers the Staff-only /honeypot and /unquarantine commands,
// the Honeypot channel message listener, and the staff alert release button handler.
func (b *Bot) SetHoneypotHandler(h *honeypot.HoneypotHandler) {
	b.honeypotHandler = h
	if h != nil {
		h.AttachSession(b.session)
		b.RegisterCommand(
			honeypot.HoneypotCommandDefinition(),
			b.wrapHandler(h.HandleHoneypotCommand, true, false),
		)
		b.RegisterCommand(
			honeypot.UnquarantineCommandDefinition(),
			b.wrapHandler(h.HandleUnquarantineCommand, true, false),
		)
		b.session.AddHandler(h.HandleMessageCreate)
	}
}

// SetQuoteHandler registers the Quote Hall of Fame slash commands (/quote)
// and Message Context Menu ("Quote to Hall of Fame"), and binds vote button interactions.
func (b *Bot) SetQuoteHandler(h *quote.QuoteHandler) {
	b.quoteHandler = h
	if h != nil {
		b.RegisterCommand(
			quote.QuoteCommandDefinition(),
			b.wrapHandler(h.HandleQuoteCommand, false, false),
		)
		b.RegisterCommand(
			quote.QuoteMessageCommandDefinition(),
			b.wrapHandler(h.HandleQuoteMessageContextMenu, false, false),
		)
	}
}

// SetPointsHandler registers the Kink Utopia Community Points & Level System commands
// (/points for all members, /points-staff and /nsfw-channel strictly for Server Staff),
// the automatic daily check-in message listener, and the guide message button interactions.
func (b *Bot) SetPointsHandler(h *points.PointsHandler) {
	b.pointsHandler = h
	if h != nil {
		b.RegisterCommand(
			points.PointsCommandDefinition(),
			b.wrapHandler(h.HandlePointsCommand, false, false),
		)
		b.RegisterCommand(
			points.PointsStaffCommandDefinition(),
			b.wrapHandler(h.HandlePointsStaffCommand, true, false),
		)
		b.RegisterCommand(
			points.NSFWChannelCommandDefinition(),
			b.wrapHandler(h.HandleNSFWChannelCommand, true, false),
		)
		b.session.AddHandler(h.HandleMessageCreate)
	}
}

// SetTempVoiceHandler registers the /vc command and the voice state listener that powers
// Level 4 (The Inner Circle) temporary/private lockable voice channels.
func (b *Bot) SetTempVoiceHandler(h *temp_voice.TempVoiceHandler) {
	b.tempVoiceHandler = h
	if h != nil {
		b.RegisterCommand(
			temp_voice.TempVoiceCommandDefinition(),
			b.wrapHandler(h.HandleTempVoiceCommand, false, false),
		)
		b.session.AddHandler(h.HandleVoiceStateUpdate)
	}
}

// SetShameBoardHandler registers the Staff-only /shameboard command and binds
// the Shame Board apology button and modal submission handlers.
func (b *Bot) SetShameBoardHandler(h *shameboard.ShameBoardHandler) {
	b.shameBoardHandler = h
	if h != nil {
		b.RegisterCommand(
			shameboard.ShameBoardCommandDefinition(),
			b.wrapHandler(h.HandleShameBoardCommand, true, false),
		)
	}
}

// SetChallengeHandler registers the Monthly Tasking Challenge commands
// (/challenge for all members, /challenge-staff for Server Staff, and /challenge-admin for Administrators),
// the submission message listener, and the Staff Approve/Deny review button & modal handlers.
func (b *Bot) SetChallengeHandler(h *challenge.ChallengeHandler) {
	b.challengeHandler = h
	if h != nil {
		b.RegisterCommand(
			challenge.ChallengeCommandDefinition(),
			b.wrapHandler(h.HandleChallengeCommand, false, false),
		)
		b.RegisterCommand(
			challenge.ChallengeStaffCommandDefinition(),
			b.wrapHandler(h.HandleChallengeStaffCommand, true, false),
		)
		b.RegisterCommand(
			challenge.ChallengeAdminCommandDefinition(),
			b.wrapAdminHandler(h.HandleChallengeAdminCommand),
		)
		b.session.AddHandler(h.HandleThreadCreate)
		b.session.AddHandler(h.HandleMessageCreate)
	}
}

// SetTemplateHandler registers the Administrator-gated server template export and apply
// slash commands (/template-export and /template-apply).
func (b *Bot) SetTemplateHandler(h *template.TemplateHandler) {
	b.templateHandler = h
	if h != nil {
		b.RegisterCommand(
			template.TemplateExportCommandDefinition(),
			b.wrapAdminHandler(h.HandleExportCommand),
		)
		b.RegisterCommand(
			template.TemplateApplyCommandDefinition(),
			b.wrapAdminHandler(h.HandleApplyCommand),
		)
	}
}

// Start opens the WebSocket connection to Discord, syncs guild slash commands,
// and warm-loads the dynamic resource cache.
func (b *Bot) Start() error {
	if err := b.session.Open(); err != nil {
		return fmt.Errorf("opening discord websocket connection: %w", err)
	}

	// Safely resolve the bot's application ID without relying on the asynchronous Ready event
	appID, err := b.resolveAppID()
	if err != nil {
		_ = b.session.Close()
		return fmt.Errorf("resolving bot application identity: %w", err)
	}

	// Bulk-overwrite guild commands to ensure immediate registration in server
	if len(b.registeredCmds) > 0 {
		_, err := b.session.ApplicationCommandBulkOverwrite(
			appID,
			b.cfg.GuildID,
			b.registeredCmds,
		)
		if err != nil {
			var restErr *discordgo.RESTError
			if errors.As(err, &restErr) && restErr.Message != nil && restErr.Message.Code == 50001 {
				b.logger.Error("failed to register slash commands: missing 'applications.commands' OAuth2 scope (Discord 50001)",
					"guild_id", b.cfg.GuildID,
					"app_id", appID,
					"cause", "The bot was invited without the 'applications.commands' OAuth2 scope, or DISCORD_GUILD_ID is incorrect",
					"action_required", fmt.Sprintf(
						"Re-authorize the bot using this URL: https://discord.com/oauth2/authorize?client_id=%s&scope=bot%%20applications.commands&permissions=8",
						appID,
					),
				)
			} else {
				b.logger.Error("failed to register slash commands with guild",
					"guild_id", b.cfg.GuildID,
					"app_id", appID,
					"error", err,
				)
			}
		} else {
			b.logger.Info("slash commands synchronized with guild", "count", len(b.registeredCmds), "guild_id", b.cfg.GuildID)
		}
	}

	// Warm-load the resource cache with server roles and channels
	if b.cache != nil {
		if err := b.cache.SyncFromSession(b.session, b.cfg.GuildID); err != nil {
			b.logger.Warn("initial resource cache sync completed with warning", "error", err)
		}
	}

	// Sweep server to ensure all unassigned human members receive the unverified role
	if b.memberHandler != nil && b.cfg.UnverifiedRoleID != "" {
		go func() {
			if err := b.memberHandler.SyncUnassignedMembers(b.session, b.cfg.VerifiedRoleID, b.cfg.IDVerifiedRoleID); err != nil {
				b.logger.Warn("unverified member sync sweep completed with warning", "error", err)
			}
		}()
	}

	return nil
}

// resolveAppID safely extracts the application/user ID from local session state
// or falls back to querying the Discord REST API (/users/@me) if the gateway Ready packet
// has not yet been processed.
func (b *Bot) resolveAppID() (string, error) {
	if b.session.State != nil && b.session.State.User != nil && b.session.State.User.ID != "" {
		return b.session.State.User.ID, nil
	}

	u, err := b.session.User("@me")
	if err != nil {
		return "", err
	}

	if b.session.State != nil && b.session.State.User == nil {
		b.session.State.User = u
	}

	return u.ID, nil
}

// Stop cleanly closes the Discord WebSocket session during container shutdown.
func (b *Bot) Stop() error {
	b.logger.Info("closing discord websocket session")
	if b.cmdQueue != nil {
		b.cmdQueue.Stop(5 * time.Second)
	}
	if b.rateLimiter != nil {
		b.rateLimiter.Stop()
	}
	return b.session.Close()
}

// wrapHandler constructs an enterprise middleware pipeline for slash commands:
// 1. RecoverPanic: Catches runtime panics gracefully
// 2. RateLimit: Protects bot from user command flood and prevents Discord API rate limit starvation
// 3. WithTimeoutGuard: Ensures slow commands auto-defer before 1.5s, preventing Discord 3s timeouts
// 4. RequireRoles: Enforces staff role authorization when required
func (b *Bot) wrapHandler(handler InteractionHandlerFunc, staffOnly bool, exemptFromRateLimit bool) InteractionHandlerFunc {
	var allowedRoles []string
	if staffOnly {
		allowedRoles = b.cfg.TicketStaffRoleIDs()
	}
	return b.wrapRolesHandler(handler, allowedRoles, exemptFromRateLimit)
}

func (b *Bot) wrapRolesHandler(handler InteractionHandlerFunc, allowedRoles []string, exemptFromRateLimit bool) InteractionHandlerFunc {
	h := handler
	if len(allowedRoles) > 0 {
		h = RequireRoles(allowedRoles, b.logger, h)
	}
	h = WithTimeoutGuard(1200*time.Millisecond, h)

	var exempt []string
	if exemptFromRateLimit {
		exempt = []string{"red"}
	}
	h = RateLimit(b.rateLimiter, b.cfg.IDVerifyReviewerRoleIDs(), exempt, b.logger, h)
	return RecoverPanic(b.logger, h)
}

// wrapModeratorHandler enforces that the caller holds either a configured Server Staff role
// or Discord moderation permissions (Moderate Members, Kick, Ban, Manage Messages, or Administrator).
func (b *Bot) wrapModeratorHandler(handler InteractionHandlerFunc) InteractionHandlerFunc {
	h := RequireRolesOrModerator(b.cfg.TicketStaffRoleIDs(), b.logger, handler)
	h = WithTimeoutGuard(1200*time.Millisecond, h)
	h = RateLimit(b.rateLimiter, b.cfg.IDVerifyReviewerRoleIDs(), nil, b.logger, h)
	return RecoverPanic(b.logger, h)
}

// wrapAdminHandler constructs an enterprise middleware pipeline for Administrator-only commands:
// 1. RecoverPanic: Catches runtime panics gracefully
// 2. RateLimit: Protects bot from user command flood
// 3. WithTimeoutGuard: Ensures slow commands auto-defer before 1.5s
// 4. RequireAdmin: Strictly enforces Discord Administrator permission or Guild Ownership
func (b *Bot) wrapAdminHandler(handler InteractionHandlerFunc) InteractionHandlerFunc {
	h := RequireAdmin(b.logger, handler)
	h = WithTimeoutGuard(1200*time.Millisecond, h)
	h = RateLimit(b.rateLimiter, b.cfg.StaffRoleIDs, nil, b.logger, h)
	return RecoverPanic(b.logger, h)
}

// isStaffMember checks if the interaction author holds any configured staff or helper role.
func (b *Bot) isStaffMember(i *discordgo.InteractionCreate) bool {
	if i == nil || i.Member == nil {
		return false
	}
	staffMap := make(map[string]struct{}, len(b.cfg.StaffRoleIDs))
	for _, id := range b.cfg.StaffRoleIDs {
		staffMap[id] = struct{}{}
	}
	return HasAnyRole(i.Member.Roles, staffMap)
}

// handleInteraction routes incoming interactions and logs structured request telemetry.
func (b *Bot) handleInteraction(s *discordgo.Session, i *discordgo.InteractionCreate) {
	if i == nil || i.Interaction == nil {
		return
	}

	start := time.Now()
	var userID, username string
	if i.Member != nil && i.Member.User != nil {
		userID = i.Member.User.ID
		username = i.Member.User.Username
	} else if i.User != nil {
		userID = i.User.ID
		username = i.User.Username
	}

	switch i.Type {
	case discordgo.InteractionApplicationCommand:
		cmdData := i.ApplicationCommandData()
		cmdName := cmdData.Name
		subCmd := extractSubcommandName(cmdData.Options)

		b.logger.Info("received slash command interaction",
			"interaction_id", i.ID,
			"guild_id", i.GuildID,
			"channel_id", i.ChannelID,
			"user_id", userID,
			"username", username,
			"command", cmdName,
			"subcommand", subCmd,
		)

		if handler, exists := b.routes[cmdName]; exists {
			if b.cmdQueue != nil {
				enqueued := b.cmdQueue.Enqueue(&queue.Task{
					ID:          i.ID,
					CommandName: cmdName,
					UserID:      userID,
					Execute: func() {
						handler(s, i)
						b.logger.Info("completed slash command interaction",
							"interaction_id", i.ID,
							"command", cmdName,
							"subcommand", subCmd,
							"user_id", userID,
							"duration_ms", time.Since(start).Milliseconds(),
						)
					},
				})
				if !enqueued {
					b.logger.Error("failed to enqueue slash command interaction, falling back to direct execution",
						"interaction_id", i.ID,
						"command", cmdName,
					)
					handler(s, i)
					b.logger.Info("completed slash command interaction",
						"interaction_id", i.ID,
						"command", cmdName,
						"subcommand", subCmd,
						"user_id", userID,
						"duration_ms", time.Since(start).Milliseconds(),
					)
				}
			} else {
				handler(s, i)
				b.logger.Info("completed slash command interaction",
					"interaction_id", i.ID,
					"command", cmdName,
					"subcommand", subCmd,
					"user_id", userID,
					"duration_ms", time.Since(start).Milliseconds(),
				)
			}
		} else {
			b.logger.Warn("no handler registered for slash command",
				"command", cmdName,
				"interaction_id", i.ID,
			)
		}

	case discordgo.InteractionApplicationCommandAutocomplete:
		cmdData := i.ApplicationCommandData()
		cmdName := cmdData.Name
		subCmd := extractSubcommandName(cmdData.Options)

		b.logger.Info("received autocomplete interaction",
			"interaction_id", i.ID,
			"guild_id", i.GuildID,
			"channel_id", i.ChannelID,
			"user_id", userID,
			"username", username,
			"command", cmdName,
			"subcommand", subCmd,
		)

		if cmdName == "reaction-panel" && b.rrHandler != nil {
			// Guard autocomplete with RBAC so only Staff and Server Helpers can see EC2 filenames
			RecoverPanic(b.logger, RequireRoles(b.cfg.StaffRoleIDs, b.logger, b.rrHandler.HandleAutocomplete))(s, i)
		}

		b.logger.Info("completed autocomplete interaction",
			"interaction_id", i.ID,
			"command", cmdName,
			"duration_ms", time.Since(start).Milliseconds(),
		)

	case discordgo.InteractionMessageComponent:
		compData := i.MessageComponentData()
		b.logger.Info("received component interaction",
			"interaction_id", i.ID,
			"guild_id", i.GuildID,
			"channel_id", i.ChannelID,
			"user_id", userID,
			"username", username,
			"custom_id", compData.CustomID,
			"component_type", compData.ComponentType,
		)

		if b.versionHandler != nil && b.versionHandler.HandleComponentInteraction(s, i) {
			break
		}

		if b.spoilerTTLHandler != nil && b.spoilerTTLHandler.HandleComponentInteraction(s, i) {
			break
		}

		if b.honeypotHandler != nil && b.honeypotHandler.HandleComponentInteraction(s, i) {
			break
		}

		if b.quoteHandler != nil && b.quoteHandler.HandleComponentInteraction(s, i) {
			break
		}

		// Guard button clicks from rapid user spam to prevent dropped responses
		if userID != "" && b.rateLimiter != nil && !b.isStaffMember(i) {
			if allowed, wait := b.rateLimiter.Allow(userID); !allowed {
				waitSec := int(wait.Seconds())
				if waitSec < 1 {
					waitSec = 1
				}
				b.logger.Warn("button interaction rate limited",
					"user_id", userID,
					"custom_id", compData.CustomID,
					"retry_after_sec", waitSec,
				)
				respondForbidden(s, i, fmt.Sprintf("⏱️ **Slow down!** You are clicking buttons too quickly. Please wait %d second(s).", waitSec))
				break
			}
		}

		if b.filterHandler != nil && b.filterHandler.HandleComponentInteraction(s, i) {
			break
		}

		if b.idVerifyHandler != nil && b.idVerifyHandler.HandleComponentInteraction(s, i) {
			break
		}

		if b.tempVoiceHandler != nil && b.tempVoiceHandler.HandleComponentInteraction(s, i) {
			break
		}

		if b.pointsHandler != nil && b.pointsHandler.HandleComponentInteraction(s, i) {
			break
		}

		if b.shameBoardHandler != nil && b.shameBoardHandler.HandleComponentInteraction(s, i) {
			break
		}

		if b.challengeHandler != nil && b.challengeHandler.HandleComponentInteraction(s, i) {
			break
		}

		if b.ticketHandler != nil {
			RecoverPanic(b.logger, b.ticketHandler.HandleComponentInteraction)(s, i)
		}

	case discordgo.InteractionModalSubmit:
		modalData := i.ModalSubmitData()
		b.logger.Info("received modal submit interaction",
			"interaction_id", i.ID,
			"guild_id", i.GuildID,
			"channel_id", i.ChannelID,
			"user_id", userID,
			"username", username,
			"custom_id", modalData.CustomID,
		)
		if b.idVerifyHandler != nil && b.idVerifyHandler.HandleModalSubmit(s, i) {
			break
		}
		if b.shameBoardHandler != nil && b.shameBoardHandler.HandleModalSubmit(s, i) {
			break
		}
		if b.challengeHandler != nil && b.challengeHandler.HandleModalSubmit(s, i) {
			break
		}
		if b.ticketHandler != nil {
			RecoverPanic(b.logger, b.ticketHandler.HandleModalSubmit)(s, i)
		}

	default:
		b.logger.Info("received interaction of type",
			"interaction_id", i.ID,
			"type", int(i.Type),
			"guild_id", i.GuildID,
			"user_id", userID,
		)
	}
}

func extractSubcommandName(opts []*discordgo.ApplicationCommandInteractionDataOption) string {
	if len(opts) > 0 && opts[0].Type == discordgo.ApplicationCommandOptionSubCommand {
		return opts[0].Name
	}
	return ""
}
