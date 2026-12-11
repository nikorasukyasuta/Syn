package reaction_role

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/discord/handlers/common"
	"syn/internal/discord/syncutil"
	"syn/internal/domain"
	"syn/internal/service"
)

// ReactionRoleHandler manages panel post creation, role linking, and live reaction events.
type ReactionRoleHandler struct {
	svc               *service.ReactionRoleService
	lockMgr           *syncutil.UserLockManager
	logger            *slog.Logger
	joinAskToDMRoleID string
	askToDMRoleID     string
	dmsOpenRoleID     string
	dmsClosedRoleID   string
}

// NewReactionRoleHandler constructs a new ReactionRoleHandler.
func NewReactionRoleHandler(svc *service.ReactionRoleService, logger *slog.Logger) *ReactionRoleHandler {
	return &ReactionRoleHandler{svc: svc, logger: logger}
}

// SetLockManager attaches a UserLockManager for serializing concurrent member role changes.
func (h *ReactionRoleHandler) SetLockManager(lm *syncutil.UserLockManager) {
	h.lockMgr = lm
}

// SetDMRoles configures the initial join "Ask To DM" role ID and the reaction panel's
// normal "Ask To DM", "DM's Open", and "DM's Closed" role IDs so claiming any of those
// automatically removes the initial join "Ask To DM" role.
func (h *ReactionRoleHandler) SetDMRoles(joinAskToDMRoleID, askToDMRoleID, dmsOpenRoleID, dmsClosedRoleID string) {
	h.joinAskToDMRoleID = strings.TrimSpace(joinAskToDMRoleID)
	h.askToDMRoleID = strings.TrimSpace(askToDMRoleID)
	h.dmsOpenRoleID = strings.TrimSpace(dmsOpenRoleID)
	h.dmsClosedRoleID = strings.TrimSpace(dmsClosedRoleID)
}

// HandlePanelCommand routes /reaction-panel subcommands (create, set-image, add-role, remove-role).
func (h *ReactionRoleHandler) HandlePanelCommand(s *discordgo.Session, i *discordgo.InteractionCreate) {
	data, ok := i.Data.(discordgo.ApplicationCommandInteractionData)
	if !ok || len(data.Options) == 0 {
		return
	}

	sub := data.Options[0]
	switch sub.Name {
	case "create":
		h.handleCreatePanel(s, i, sub.Options)
	case "set-image":
		h.handleSetImage(s, i, sub.Options)
	case "add-role":
		h.handleAddRole(s, i, sub.Options)
	case "remove-role":
		h.handleRemoveRole(s, i, sub.Options)
	}
}

// handleAddRole links an emoji and role to the panel message, edits the Embed, and seeds the reaction.
func (h *ReactionRoleHandler) handleAddRole(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	opts []*discordgo.ApplicationCommandInteractionDataOption,
) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	optMap := optionsToMap(opts)
	messageID := strings.TrimSpace(optMap["message_id"].StringValue())
	rawEmoji := strings.TrimSpace(optMap["emoji"].StringValue())

	var roleID string
	var explicitRoleIDProvided bool
	if rIDOpt, ok := optMap["role_id"]; ok {
		if trimmed := strings.TrimSpace(rIDOpt.StringValue()); trimmed != "" {
			roleID = strings.TrimSuffix(strings.TrimPrefix(trimmed, "<@&"), ">")
			explicitRoleIDProvided = true
		}
	}
	if roleID == "" {
		if rOpt, ok := optMap["role"]; ok {
			if r := rOpt.RoleValue(s, i.GuildID); r != nil {
				roleID = r.ID
			} else {
				roleID = rOpt.StringValue()
			}
		}
	}
	if roleID == "" {
		common.RespondEphemeral(s, i, "❌ Could not resolve target role.")
		return
	}

	// If the role was selected via Discord's standard @Role picker (which resolves duplicate role names
	// to the first role with that name in the guild), automatically disambiguate if that role is already
	// bound on another panel while a second role with the same name is unbound.
	if !explicitRoleIDProvided {
		roleID = h.disambiguateDuplicateNamedRole(ctx, s, i.GuildID, messageID, roleID)
	}

	label := ""
	if lOpt, ok := optMap["label"]; ok {
		label = strings.TrimSpace(lOpt.StringValue())
	}

	requiresVerified := true
	if vOpt, ok := optMap["requires_verified"]; ok {
		requiresVerified = vOpt.BoolValue()
	}

	var explicitChannelID string
	if cOpt, ok := optMap["channel"]; ok && cOpt.ChannelValue(s) != nil {
		explicitChannelID = cOpt.ChannelValue(s).ID
	}

	// Locate target channel and message (supporting cross-channel execution)
	channelID, targetMsg, err := h.resolveMessageChannel(ctx, s, i.GuildID, i.ChannelID, messageID, explicitChannelID)
	if err != nil || targetMsg == nil || len(targetMsg.Embeds) == 0 {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Could not find a valid bot panel embed with `message_id` `%s`. (If the panel is in a private/restricted channel, pass the `channel` parameter or check bot permissions).", messageID))
		return
	}
	if s.State != nil && s.State.User != nil && targetMsg.Author != nil && targetMsg.Author.ID != s.State.User.ID {
		common.RespondEphemeral(s, i, "❌ That message was not created by this bot.")
		return
	}

	emojiAPIName := NormalizeEmojiInput(rawEmoji)

	rr := &domain.ReactionRole{
		GuildID:          i.GuildID,
		ChannelID:        channelID,
		MessageID:        messageID,
		EmojiAPIName:     emojiAPIName,
		EmojiDisplay:     rawEmoji,
		RoleID:           roleID,
		Description:      label,
		RequiresVerified: requiresVerified,
	}

	// 1. Validate RBAC & Protected Role Denylist, then save to PostgreSQL
	if err := h.svc.CreateBinding(ctx, i.Member.User.ID, i.Member.Roles, rr); err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("⛔ Cannot link role: %v", err.Error()))
		return
	}

	// 2. Have the bot react to the panel post with the emoji first (validates the emoji exists)
	if err := s.MessageReactionAdd(channelID, messageID, emojiAPIName); err != nil {
		// Rollback database mapping if the emoji was invalid or bot lacks permission
		_ = h.svc.RemoveBinding(ctx, i.Member.User.ID, i.Member.Roles, i.GuildID, messageID, emojiAPIName)
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to add reaction `%s` to panel in <#%s>: %v. Ensure the bot has 'Add Reactions' permission in that channel.", rawEmoji, channelID, err))
		return
	}

	// 3. Rebuild the Embed post with all linked roles from PostgreSQL
	if err := h.refreshPanelEmbed(ctx, s, i.GuildID, channelID, targetMsg); err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("⚠️ Role linked and reaction added, but failed to update embed text: %v", err))
		return
	}

	msgText := fmt.Sprintf("✅ Added %s → <@&%s> to panel `%s` in <#%s> (`18+ Required: %t`).", rawEmoji, roleID, messageID, channelID, requiresVerified)

	// Check channel permissions and role hierarchy for proactive warnings
	if missing := h.checkChannelPermissions(s, channelID); len(missing) > 0 {
		msgText += fmt.Sprintf("\n\n⚠️ **Channel Permission Warning**: Bot is missing permission(s) in <#%s>: `%s`. Discord will not deliver member reaction events to the bot until granted.", channelID, strings.Join(missing, ", "))
	}
	if okHierarchy, hierarchyWarn := h.checkRoleHierarchy(s, i.GuildID, roleID); !okHierarchy {
		msgText += "\n\n" + hierarchyWarn
	}

	common.RespondEphemeral(s, i, msgText)
}

// handleRemoveRole unlinks an emoji from the panel, removes the reaction, and refreshes the Embed post.
func (h *ReactionRoleHandler) handleRemoveRole(
	s *discordgo.Session,
	i *discordgo.InteractionCreate,
	opts []*discordgo.ApplicationCommandInteractionDataOption,
) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	optMap := optionsToMap(opts)
	messageID := strings.TrimSpace(optMap["message_id"].StringValue())
	rawEmoji := strings.TrimSpace(optMap["emoji"].StringValue())
	emojiAPIName := NormalizeEmojiInput(rawEmoji)

	var explicitChannelID string
	if cOpt, ok := optMap["channel"]; ok && cOpt.ChannelValue(s) != nil {
		explicitChannelID = cOpt.ChannelValue(s).ID
	}

	channelID, targetMsg, err := h.resolveMessageChannel(ctx, s, i.GuildID, i.ChannelID, messageID, explicitChannelID)
	if err != nil || targetMsg == nil || len(targetMsg.Embeds) == 0 {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Could not find a valid bot panel embed with `message_id` `%s`.", messageID))
		return
	}
	if s.State != nil && s.State.User != nil && targetMsg.Author != nil && targetMsg.Author.ID != s.State.User.ID {
		common.RespondEphemeral(s, i, "❌ That message was not created by this bot.")
		return
	}

	if err := h.svc.RemoveBinding(ctx, i.Member.User.ID, i.Member.Roles, i.GuildID, messageID, emojiAPIName); err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("❌ Failed to remove role binding: %v", err))
		return
	}

	// Remove all instances of that emoji reaction from the message
	_ = s.MessageReactionsRemoveEmoji(channelID, messageID, emojiAPIName)

	if err := h.refreshPanelEmbed(ctx, s, i.GuildID, channelID, targetMsg); err != nil {
		common.RespondEphemeral(s, i, fmt.Sprintf("⚠️ Binding removed, but failed to refresh panel embed: %v", err))
		return
	}

	common.RespondEphemeral(s, i, fmt.Sprintf("✅ Unlinked %s and updated panel `%s` in <#%s>.", rawEmoji, messageID, channelID))
}

// refreshPanelEmbed queries PostgreSQL for all roles attached to the panel and edits the Discord message.
func (h *ReactionRoleHandler) refreshPanelEmbed(
	ctx context.Context,
	s *discordgo.Session,
	guildID, channelID string,
	msg *discordgo.Message,
) error {
	bindings, err := h.svc.ListMessageBindings(ctx, guildID, msg.ID)
	if err != nil {
		return err
	}

	var lines []string
	for _, b := range bindings {
		badge := ""
		if b.RequiresVerified {
			badge = " *(18+ Verified)*"
		}
		if b.Description != "" {
			lines = append(lines, fmt.Sprintf("%s — <@&%s> • %s%s", b.EmojiDisplay, b.RoleID, b.Description, badge))
		} else {
			lines = append(lines, fmt.Sprintf("%s — <@&%s>%s", b.EmojiDisplay, b.RoleID, badge))
		}
	}

	fieldVal := "*No roles linked yet. Use `/reaction-panel add-role`.*"
	if len(lines) > 0 {
		fieldVal = strings.Join(lines, "\n")
	}

	embed := msg.Embeds[0]
	// Strip the initial placeholder text if present
	embed.Description = strings.ReplaceAll(
		embed.Description,
		"\n\n*No roles linked yet. Staff can add roles using `/reaction-panel add-role`.*",
		"",
	)
	embed.Fields = []*discordgo.MessageEmbedField{
		{
			Name:  "Available Roles",
			Value: fieldVal,
		},
	}

	_, err = s.ChannelMessageEditEmbed(channelID, msg.ID, embed)
	return err
}

// resolveMessageChannel locates which channel a message belongs to.
func (h *ReactionRoleHandler) resolveMessageChannel(
	ctx context.Context,
	s *discordgo.Session,
	guildID, currentChannelID, messageID, explicitChannelID string,
) (string, *discordgo.Message, error) {
	// 1. If explicit channel was specified by user
	if explicitChannelID != "" {
		if msg, err := s.ChannelMessage(explicitChannelID, messageID); err == nil && msg != nil {
			return explicitChannelID, msg, nil
		}
	}

	// 2. Query saved panel metadata from PostgreSQL
	if h.svc != nil {
		if panel, err := h.svc.GetPanelMetadata(ctx, guildID, messageID); err == nil && panel != nil && panel.ChannelID != "" {
			if msg, err := s.ChannelMessage(panel.ChannelID, messageID); err == nil && msg != nil {
				return panel.ChannelID, msg, nil
			}
		}
	}

	// 3. Try the current channel where command was executed
	if currentChannelID != "" {
		if msg, err := s.ChannelMessage(currentChannelID, messageID); err == nil && msg != nil {
			return currentChannelID, msg, nil
		}
	}

	// 4. Fallback search across all text channels in the guild
	if guildID != "" {
		channels, err := s.GuildChannels(guildID)
		if err == nil {
			for _, ch := range channels {
				if ch.Type == discordgo.ChannelTypeGuildText || ch.Type == discordgo.ChannelTypeGuildNews {
					if ch.ID == currentChannelID || ch.ID == explicitChannelID {
						continue
					}
					if msg, err := s.ChannelMessage(ch.ID, messageID); err == nil && msg != nil {
						return ch.ID, msg, nil
					}
				}
			}
		}
	}

	return "", nil, fmt.Errorf("message %s not found in any accessible channel", messageID)
}

// checkChannelPermissions verifies the bot has the necessary permissions in a channel.
func (h *ReactionRoleHandler) checkChannelPermissions(s *discordgo.Session, channelID string) []string {
	if s.State == nil || s.State.User == nil || channelID == "" {
		return nil
	}
	perms, err := s.UserChannelPermissions(s.State.User.ID, channelID)
	if err != nil {
		return nil
	}
	var missing []string
	if perms&discordgo.PermissionViewChannel == 0 {
		missing = append(missing, "View Channel")
	}
	if perms&discordgo.PermissionReadMessageHistory == 0 {
		missing = append(missing, "Read Message History")
	}
	if perms&discordgo.PermissionAddReactions == 0 {
		missing = append(missing, "Add Reactions")
	}
	return missing
}

// checkRoleHierarchy checks if the target role is below the bot's highest role in Discord's hierarchy.
func (h *ReactionRoleHandler) checkRoleHierarchy(s *discordgo.Session, guildID, roleID string) (bool, string) {
	if s.State == nil || s.State.User == nil || guildID == "" || roleID == "" {
		return true, ""
	}
	roles, err := s.GuildRoles(guildID)
	if err != nil {
		return true, ""
	}

	var targetRole *discordgo.Role
	for _, r := range roles {
		if r.ID == roleID {
			targetRole = r
			break
		}
	}
	if targetRole == nil {
		return true, ""
	}

	botMember, err := s.GuildMember(guildID, s.State.User.ID)
	if err != nil {
		return true, ""
	}

	rolePosMap := make(map[string]int, len(roles))
	for _, r := range roles {
		rolePosMap[r.ID] = r.Position
	}

	botHighestPos := 0
	for _, rid := range botMember.Roles {
		if pos, ok := rolePosMap[rid]; ok && pos > botHighestPos {
			botHighestPos = pos
		}
	}

	if targetRole.Position >= botHighestPos {
		return false, fmt.Sprintf("⚠️ **Role Hierarchy Warning**: The role `@%s` (position %d) is higher than or equal to the bot's highest role (position %d). Discord will reject role assignment with 403 Forbidden (Error 50013). In Server Settings → Roles, drag the bot's role ABOVE this role.", targetRole.Name, targetRole.Position, botHighestPos)
	}

	return true, ""
}

func optionsToMap(opts []*discordgo.ApplicationCommandInteractionDataOption) map[string]*discordgo.ApplicationCommandInteractionDataOption {
	m := make(map[string]*discordgo.ApplicationCommandInteractionDataOption, len(opts))
	for _, o := range opts {
		m[o.Name] = o
	}
	return m
}

// NormalizeEmojiInput converts "<:rope:123456>" or "<a:spin:123456>" into "rope:123456".
func NormalizeEmojiInput(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "<a:") && strings.HasSuffix(trimmed, ">") {
		return strings.TrimSuffix(strings.TrimPrefix(trimmed, "<a:"), ">")
	}
	if strings.HasPrefix(trimmed, "<:") && strings.HasSuffix(trimmed, ">") {
		return strings.TrimSuffix(strings.TrimPrefix(trimmed, "<:"), ">")
	}
	return trimmed
}
