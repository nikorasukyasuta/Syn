package verify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/discord/cache"
	"syn/internal/discord/handlers/common"
	"syn/internal/discord/handlers/member"
	"syn/internal/discord/syncutil"
	"syn/internal/domain"
	"syn/internal/service"
)

// VerifyCommandDefinition returns the Discord Slash Command specification.
func VerifyCommandDefinition() *discordgo.ApplicationCommand {
	dmPermission := false

	return &discordgo.ApplicationCommand{
		Name:         "verify-member",
		Description:  "[Staff/Helpers/ID Reviewers] Verify a member as 18+ and grant access role",
		DMPermission: &dmPermission,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Type:        discordgo.ApplicationCommandOptionUser,
				Name:        "member",
				Description: "The Discord member who completed 18+ age verification",
				Required:    true,
			},
		},
	}
}

// VerifyHandler connects Discord slash commands to the VerificationService.
type VerifyHandler struct {
	svc              *service.VerificationService
	pointsSvc        *service.PointsService
	cache            *cache.ResourceCache
	rolesChannelID   string
	verifiedRoleID   string
	unverifiedRoleID string
	lockMgr          *syncutil.UserLockManager
	logger           *slog.Logger
	onTicketComplete func(ctx context.Context, s *discordgo.Session, guildID, channelID, actorID string, actorRoles []string, targetUserID string)
}

// SetOnTicketComplete registers a callback invoked after /verify-member succeeds so any active
// 18+ ID verification ticket channel for the verified member is automatically closed and purged.
func (h *VerifyHandler) SetOnTicketComplete(fn func(ctx context.Context, s *discordgo.Session, guildID, channelID, actorID string, actorRoles []string, targetUserID string)) {
	h.onTicketComplete = fn
}

// SetPointsService attaches the PointsService so that newly 18+ verified members
// immediately receive any Level 2+ Discord roles they have unlocked with points.
func (h *VerifyHandler) SetPointsService(svc *service.PointsService) {
	h.pointsSvc = svc
}

// SetWelcomeConfig attaches the resource cache and optional fallback roles channel ID
// used when posting the post-verification welcome message in #general.
func (h *VerifyHandler) SetWelcomeConfig(resCache *cache.ResourceCache, rolesChannelID string) {
	h.cache = resCache
	h.rolesChannelID = strings.TrimSpace(rolesChannelID)
}

// NewVerifyHandler initializes the Discord command handler.
func NewVerifyHandler(svc *service.VerificationService, verifiedRoleID, unverifiedRoleID string, lockMgr *syncutil.UserLockManager, loggers ...*slog.Logger) *VerifyHandler {
	var l *slog.Logger
	if len(loggers) > 0 && loggers[0] != nil {
		l = loggers[0]
	} else {
		l = slog.Default()
	}

	return &VerifyHandler{
		svc:              svc,
		verifiedRoleID:   verifiedRoleID,
		unverifiedRoleID: unverifiedRoleID,
		lockMgr:          lockMgr,
		logger:           l,
	}
}

// HandleVerifyCommand processes the /verify-member slash command.
// If the member holds the Unverified role, it is removed and replaced with the 18+ Verified role.
func (h *VerifyHandler) HandleVerifyCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	data, ok := i.Data.(discordgo.ApplicationCommandInteractionData)
	if !ok || len(data.Options) == 0 {
		respondEphemeral(s, i, "Target user is required.")
		return
	}
	targetUser := data.Options[0].UserValue(s)
	if targetUser == nil {
		respondEphemeral(s, i, "Could not resolve target member.")
		return
	}

	if h.lockMgr != nil {
		unlock := h.lockMgr.Lock(targetUser.ID)
		defer unlock()
	}

	hasUnverified, err := h.VerifyMemberCore(ctx, s, i.GuildID, i.Member.User.ID, i.Member.Roles, targetUser.ID)
	if err != nil {
		respondEphemeral(s, i, err.Error())
		return
	}

	if h.onTicketComplete != nil {
		h.onTicketComplete(ctx, s, i.GuildID, i.ChannelID, i.Member.User.ID, i.Member.Roles, targetUser.ID)
	}

	if hasUnverified {
		respondEphemeral(s, i, fmt.Sprintf("✅ Successfully verified <@%s>: removed Unverified role and granted 18+ Verified role.", targetUser.ID))
	} else {
		respondEphemeral(s, i, fmt.Sprintf("✅ Successfully verified <@%s> and granted 18+ Verified role.", targetUser.ID))
	}
}

// VerifyMemberCore executes the full /verify-member workflow:
//  1. Marks the member as 18+ verified in the database (idempotent if already verified).
//  2. Removes the Unverified role in Discord.
//  3. Assigns the configured 18+ Verified role in Discord.
//  4. Synchronizes the member's Kink Utopia Community Level roles.
//  5. Posts a welcome message in #general (only when newly verified, preventing duplicates).
//
// Callers that use UserLockManager should acquire the per-user lock before calling VerifyMemberCore.
func (h *VerifyHandler) VerifyMemberCore(
	ctx context.Context,
	s *discordgo.Session,
	guildID, actorID string,
	actorRoles []string,
	targetUserID string,
) (bool, error) {
	alreadyVerified := false
	if h.svc != nil {
		_, err := h.svc.VerifyMember(ctx, guildID, actorID, actorRoles, targetUserID)
		if errors.Is(err, domain.ErrAlreadyVerified) {
			alreadyVerified = true
		} else if err != nil {
			return false, fmt.Errorf("Verification denied: %v", err.Error())
		}
	}

	return h.SyncVerifiedMemberRolesAndWelcome(ctx, s, guildID, targetUserID, !alreadyVerified)
}

// SyncVerifiedMemberRolesAndWelcome updates the member's Discord verification and community level roles
// and optionally posts the post-verification welcome announcement in #general.
func (h *VerifyHandler) SyncVerifiedMemberRolesAndWelcome(
	ctx context.Context,
	s *discordgo.Session,
	guildID, targetUserID string,
	postWelcome bool,
) (bool, error) {
	// Check if the target member currently holds the Unverified role
	var hasUnverified bool
	if h.unverifiedRoleID != "" && s != nil {
		if targetMember, mErr := s.GuildMember(guildID, targetUserID); mErr == nil && targetMember != nil {
			for _, r := range targetMember.Roles {
				if r == h.unverifiedRoleID {
					hasUnverified = true
					break
				}
			}
		}
	}

	// 1. Remove the Unverified role from the member
	if h.unverifiedRoleID != "" && s != nil {
		if rErr := s.GuildMemberRoleRemove(guildID, targetUserID, h.unverifiedRoleID); rErr != nil {
			h.logger.Warn("failed to remove unverified role in discord",
				"guild_id", guildID,
				"user_id", targetUserID,
				"role_id", h.unverifiedRoleID,
				"error", rErr,
			)
		} else {
			h.logger.Info("removed unverified role from member",
				"guild_id", guildID,
				"user_id", targetUserID,
				"role_id", h.unverifiedRoleID,
			)
		}
	}

	// 2. Replace with the 18+ Verified member role in Discord
	if h.verifiedRoleID != "" && s != nil {
		if aErr := s.GuildMemberRoleAdd(guildID, targetUserID, h.verifiedRoleID); aErr != nil {
			h.logger.Error("failed to assign verified role in discord",
				"guild_id", guildID,
				"user_id", targetUserID,
				"role_id", h.verifiedRoleID,
				"error", aErr,
			)
			return hasUnverified, errors.New("Database updated, but failed to assign Discord verified role. Check bot role hierarchy.")
		}
		h.logger.Info("assigned verified role to member",
			"guild_id", guildID,
			"user_id", targetUserID,
			"role_id", h.verifiedRoleID,
		)
	}

	// 3. Synchronize unlocked Kink Utopia Community Level roles
	if h.pointsSvc != nil {
		h.pointsSvc.SetDiscord(s)
		highest := domain.LevelCurious
		if mp, pErr := h.pointsSvc.GetMemberPoints(ctx, guildID, targetUserID); pErr == nil && mp != nil && mp.HighestLevel > highest {
			highest = mp.HighestLevel
		}
		h.pointsSvc.SyncMemberLevelRoles(guildID, targetUserID, highest)
	}

	// 4. Post welcome message in #general pointing to #more-kink-roles and #about-me
	if postWelcome {
		PostGeneralWelcomeMessage(s, h.cache, guildID, targetUserID, h.rolesChannelID, h.logger)
	}

	return hasUnverified, nil
}

// PostGeneralWelcomeMessage posts the second (post-ID-verification) welcome announcement in the
// server's #general text chat, announcing that the member has verified and joined the server
// and directing them to #more-kink-roles and #about-me.
func PostGeneralWelcomeMessage(
	s *discordgo.Session,
	resCache *cache.ResourceCache,
	guildID, targetUserID, fallbackRolesChannelID string,
	logger *slog.Logger,
) {
	member.SendVerifiedGeneralWelcome(s, resCache, guildID, targetUserID, fallbackRolesChannelID, logger)
}

func respondEphemeral(s *discordgo.Session, i *discordgo.InteractionCreate, message string) {
	common.RespondEphemeral(s, i, message)
}
