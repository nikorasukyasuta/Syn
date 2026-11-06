package reaction_role

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/domain"
)

// ReactionRoleCommandDefinition defines /reaction-panel using local EC2 image filenames + Autocomplete.
func ReactionRoleCommandDefinition() *discordgo.ApplicationCommand {
	var defaultPerms int64 = 0
	dmPerm := false

	return &discordgo.ApplicationCommand{
		Name:                     "reaction-panel",
		Description:              "[Staff/Helpers Only] Generate reaction role panels using local EC2 photos",
		DefaultMemberPermissions: &defaultPerms,
		DMPermission:             &dmPerm,
		Options: []*discordgo.ApplicationCommandOption{
			{
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Name:        "create",
				Description: "Generate a new Reaction Role embed post with photos from the EC2 instance",
				Options: []*discordgo.ApplicationCommandOption{
					{
						Type:        discordgo.ApplicationCommandOptionString,
						Name:        "title",
						Description: "Title of the panel (e.g., 'Dynamic & Kink Roles')",
						Required:    true,
					},
					{
						Type:        discordgo.ApplicationCommandOptionString,
						Name:        "intro",
						Description: "Introductory instructions shown at the top of the post",
						Required:    true,
					},
					{
						Type:        discordgo.ApplicationCommandOptionChannel,
						Name:        "channel",
						Description: "Target channel to post this panel in (defaults to current channel)",
						Required:    false,
						ChannelTypes: []discordgo.ChannelType{
							discordgo.ChannelTypeGuildText,
							discordgo.ChannelTypeGuildNews,
						},
					},
					{
						Type:         discordgo.ApplicationCommandOptionString,
						Name:         "banner_file",
						Description:  "Filename of the bottom banner photo on EC2 (e.g., dynamic_banner.png)",
						Required:     false,
						Autocomplete: true, // Populates dropdown from EC2 /app/assets/panels directory!
					},
					{
						Type:         discordgo.ApplicationCommandOptionString,
						Name:         "thumbnail_file",
						Description:  "Filename of the top-right thumbnail photo on EC2 (e.g., crest.png)",
						Required:     false,
						Autocomplete: true,
					},
					{
						Type:        discordgo.ApplicationCommandOptionString,
						Name:        "color_hex",
						Description: "Optional hex color code for the embed border (e.g. #E91E63 or #9B59B6)",
						Required:    false,
					},
				},
			},
			{
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Name:        "set-image",
				Description: "Swap or clear the EC2 banner/thumbnail photos on an existing panel post",
				Options: []*discordgo.ApplicationCommandOption{
					{
						Type:        discordgo.ApplicationCommandOptionString,
						Name:        "message_id",
						Description: "The Message ID of the panel post to update",
						Required:    true,
					},
					{
						Type:        discordgo.ApplicationCommandOptionChannel,
						Name:        "channel",
						Description: "Channel where the panel is located (optional, auto-detected if omitted)",
						Required:    false,
						ChannelTypes: []discordgo.ChannelType{
							discordgo.ChannelTypeGuildText,
							discordgo.ChannelTypeGuildNews,
						},
					},
					{
						Type:         discordgo.ApplicationCommandOptionString,
						Name:         "banner_file",
						Description:  "New banner filename from the EC2 instance",
						Required:     false,
						Autocomplete: true,
					},
					{
						Type:         discordgo.ApplicationCommandOptionString,
						Name:         "thumbnail_file",
						Description:  "New thumbnail filename from the EC2 instance",
						Required:     false,
						Autocomplete: true,
					},
					{
						Type:        discordgo.ApplicationCommandOptionBoolean,
						Name:        "clear_images",
						Description: "Set to True to remove all photos from this panel",
						Required:    false,
					},
				},
			},
			{
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Name:        "add-role",
				Description: "Link an emoji and role to an existing Reaction Role panel post",
				Options: []*discordgo.ApplicationCommandOption{
					{
						Type:        discordgo.ApplicationCommandOptionString,
						Name:        "message_id",
						Description: "The Message ID of the panel post",
						Required:    true,
					},
					{
						Type:        discordgo.ApplicationCommandOptionString,
						Name:        "emoji",
						Description: "The emoji to react with (Unicode like 🪢 or custom server emoji)",
						Required:    true,
					},
					{
						Type:        discordgo.ApplicationCommandOptionRole,
						Name:        "role",
						Description: "The Discord role to grant when a member reacts",
						Required:    true,
					},
					{
						Type:        discordgo.ApplicationCommandOptionChannel,
						Name:        "channel",
						Description: "Channel where the panel is located (optional, auto-detected if omitted)",
						Required:    false,
						ChannelTypes: []discordgo.ChannelType{
							discordgo.ChannelTypeGuildText,
							discordgo.ChannelTypeGuildNews,
						},
					},
					{
						Type:        discordgo.ApplicationCommandOptionString,
						Name:        "label",
						Description: "Short description next to the role on the post (e.g. 'Shibari / Rope')",
						Required:    false,
					},
					{
						Type:        discordgo.ApplicationCommandOptionBoolean,
						Name:        "requires_verified",
						Description: "Require 18+ verification to claim this role? (Default: True)",
						Required:    false,
					},
					{
						Type:         discordgo.ApplicationCommandOptionString,
						Name:         "role_id",
						Description:  "Optional: Exact Role ID or select by #HexColor (disambiguates roles with identical names)",
						Required:     false,
						Autocomplete: true,
					},
				},
			},
			{
				Type:        discordgo.ApplicationCommandOptionSubCommand,
				Name:        "remove-role",
				Description: "Unlink an emoji from a Reaction Role panel post and update the post",
				Options: []*discordgo.ApplicationCommandOption{
					{
						Type:        discordgo.ApplicationCommandOptionString,
						Name:        "message_id",
						Description: "The Message ID of the panel post",
						Required:    true,
					},
					{
						Type:        discordgo.ApplicationCommandOptionString,
						Name:        "emoji",
						Description: "The emoji to unlink",
						Required:    true,
					},
					{
						Type:        discordgo.ApplicationCommandOptionChannel,
						Name:        "channel",
						Description: "Channel where the panel is located (optional, auto-detected if omitted)",
						Required:    false,
						ChannelTypes: []discordgo.ChannelType{
							discordgo.ChannelTypeGuildText,
							discordgo.ChannelTypeGuildNews,
						},
					},
				},
			},
		},
	}
}

// HandleAutocomplete dynamically lists EC2 image files or server roles (with #HexColor and ID) as the Staff member types.
func (h *ReactionRoleHandler) HandleAutocomplete(s *discordgo.Session, i *discordgo.InteractionCreate) {
	// Find which option the user is currently typing into
	var focusedOptName string
	var focusedVal string
	for _, sub := range i.ApplicationCommandData().Options {
		for _, opt := range sub.Options {
			if opt.Focused {
				focusedOptName = opt.Name
				focusedVal = strings.ToLower(strings.TrimSpace(opt.StringValue()))
			}
		}
	}

	if focusedOptName == "role_id" {
		h.handleRoleIDAutocomplete(s, i, focusedVal)
		return
	}

	files, err := h.svc.ListEC2ImageFiles()
	if err != nil {
		h.logger.Error("failed to list EC2 images for autocomplete", "error", err)
		_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
			Type: discordgo.InteractionApplicationCommandAutocompleteResult,
			Data: &discordgo.InteractionResponseData{
				Choices: []*discordgo.ApplicationCommandOptionChoice{},
			},
		})
		return
	}

	var choices []*discordgo.ApplicationCommandOptionChoice
	for _, f := range files {
		if focusedVal == "" || strings.Contains(strings.ToLower(f), focusedVal) {
			choices = append(choices, &discordgo.ApplicationCommandOptionChoice{
				Name:  f,
				Value: f,
			})
		}
		if len(choices) >= 25 { // Discord maximum autocomplete choices
			break
		}
	}

	if choices == nil {
		choices = []*discordgo.ApplicationCommandOptionChoice{}
	}

	_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionApplicationCommandAutocompleteResult,
		Data: &discordgo.InteractionResponseData{
			Choices: choices,
		},
	})
}

func (h *ReactionRoleHandler) handleRoleIDAutocomplete(s *discordgo.Session, i *discordgo.InteractionCreate, focusedVal string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	roles := h.fetchGuildRoles(s, i.GuildID)
	boundSet := make(map[string]bool)
	if h.svc != nil {
		if bindings, err := h.svc.ListGuildBindings(ctx, i.GuildID); err == nil {
			for _, b := range bindings {
				boundSet[b.RoleID] = true
			}
		}
	}

	var choices []*discordgo.ApplicationCommandOptionChoice
	for _, r := range roles {
		if r == nil || r.ID == i.GuildID || r.Managed {
			continue
		}
		colorHex := fmt.Sprintf("#%06X", r.Color)
		statusTag := "Unbound"
		if boundSet[r.ID] {
			statusTag = "Bound on Panel"
		}
		label := fmt.Sprintf("@%s (%s • ID: %s) [%s]", r.Name, colorHex, r.ID, statusTag)
		if len(label) > 100 {
			label = label[:100]
		}
		searchTarget := strings.ToLower(label)
		if focusedVal == "" || strings.Contains(searchTarget, focusedVal) {
			choices = append(choices, &discordgo.ApplicationCommandOptionChoice{
				Name:  label,
				Value: r.ID,
			})
		}
		if len(choices) >= 25 {
			break
		}
	}

	if choices == nil {
		choices = []*discordgo.ApplicationCommandOptionChoice{}
	}

	_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionApplicationCommandAutocompleteResult,
		Data: &discordgo.InteractionResponseData{
			Choices: choices,
		},
	})
}

func (h *ReactionRoleHandler) fetchGuildRoles(s *discordgo.Session, guildID string) []*discordgo.Role {
	if s == nil || guildID == "" {
		return nil
	}
	if roles, err := s.GuildRoles(guildID); err == nil && len(roles) > 0 {
		return roles
	}
	if s.State != nil {
		if g, err := s.State.Guild(guildID); err == nil && g != nil && len(g.Roles) > 0 {
			return g.Roles
		}
	}
	return nil
}

// disambiguateDuplicateNamedRole resolves a Discord slash-command role selection when two or more
// server roles share the exact same name. Because Discord's client resolves duplicate role names in
// slash-command inputs to the first matching role, if that role is already bound on another panel
// while a sibling role with the same name is unbound, this selects the unbound sibling role.
func (h *ReactionRoleHandler) disambiguateDuplicateNamedRole(
	ctx context.Context,
	s *discordgo.Session,
	guildID, targetMessageID, selectedRoleID string,
) string {
	if h.svc == nil || guildID == "" || selectedRoleID == "" {
		return selectedRoleID
	}

	roles := h.fetchGuildRoles(s, guildID)
	if len(roles) <= 1 {
		return selectedRoleID
	}

	existingBindings, err := h.svc.ListGuildBindings(ctx, guildID)
	if err != nil || len(existingBindings) == 0 {
		return selectedRoleID
	}

	resolvedID, changed := DisambiguateDuplicateNamedRole(roles, existingBindings, targetMessageID, selectedRoleID)
	if changed {
		h.logger.Info("reaction role: disambiguated duplicate-named role already bound on another panel",
			"guild_id", guildID,
			"panel_message_id", targetMessageID,
			"defaulted_role_id", selectedRoleID,
			"resolved_role_id", resolvedID,
		)
	}
	return resolvedID
}

// DisambiguateDuplicateNamedRole checks whether selectedRoleID shares its name with one or more other
// roles in guildRoles. If selectedRoleID is already bound on an existing reaction panel and a sibling
// role with the same name is unbound (or not bound on targetMessageID), it returns the sibling's Role ID.
func DisambiguateDuplicateNamedRole(
	guildRoles []*discordgo.Role,
	existingBindings []*domain.ReactionRole,
	targetMessageID, selectedRoleID string,
) (string, bool) {
	var selectedRole *discordgo.Role
	for _, r := range guildRoles {
		if r != nil && r.ID == selectedRoleID {
			selectedRole = r
			break
		}
	}
	if selectedRole == nil {
		return selectedRoleID, false
	}

	targetName := strings.TrimSpace(selectedRole.Name)
	var sameNameRoles []*discordgo.Role
	for _, r := range guildRoles {
		if r != nil && strings.EqualFold(strings.TrimSpace(r.Name), targetName) {
			sameNameRoles = append(sameNameRoles, r)
		}
	}
	if len(sameNameRoles) <= 1 {
		return selectedRoleID, false
	}

	boundAnywhere := make(map[string]bool, len(existingBindings))
	boundOnTargetPanel := make(map[string]bool)
	for _, b := range existingBindings {
		if b == nil {
			continue
		}
		boundAnywhere[b.RoleID] = true
		if b.MessageID == targetMessageID {
			boundOnTargetPanel[b.RoleID] = true
		}
	}

	// Only disambiguate if the role Discord defaulted to is already bound on a panel
	if !boundAnywhere[selectedRoleID] {
		return selectedRoleID, false
	}

	// Priority 1: Pick a sibling role with the same name that is not bound on any panel yet
	for _, cand := range sameNameRoles {
		if cand.ID != selectedRoleID && !boundAnywhere[cand.ID] {
			return cand.ID, true
		}
	}

	// Priority 2: Pick a sibling role with the same name that is not bound on the current target panel
	for _, cand := range sameNameRoles {
		if cand.ID != selectedRoleID && !boundOnTargetPanel[cand.ID] {
			return cand.ID, true
		}
	}

	return selectedRoleID, false
}

