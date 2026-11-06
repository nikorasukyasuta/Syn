package member

import (
	"fmt"
	"strings"

	"github.com/bwmarrin/discordgo"

	"syn/internal/discord/cache"
	"syn/internal/discord/handlers/common"
)

// SetWelcome configures the welcome channel, the personal-roles channel and the cache used to find the ticket hub.
func (h *MemberJoinHandler) SetWelcome(welcomeChannelID, rolesChannelID string, resCache *cache.ResourceCache) {
	h.welcomeChannelID = strings.TrimSpace(welcomeChannelID)
	h.rolesChannelID = strings.TrimSpace(rolesChannelID)
	h.cache = resCache
}

func (h *MemberJoinHandler) ticketHubRef() string {
	if h.cache != nil {
		if id, ok := h.cache.GetChannelID(common.DefaultTicketHubChannelName); ok {
			return "<#" + id + ">"
		}
	}
	return "the **#" + common.DefaultTicketHubChannelName + "** channel"
}

func (h *MemberJoinHandler) rolesRef() string {
	if h.rolesChannelID != "" {
		return "<#" + h.rolesChannelID + ">"
	}
	return "the roles channel"
}

// sendWelcome posts the public welcome in the welcome channel and sends a detailed DM.
func (h *MemberJoinHandler) sendWelcome(s *discordgo.Session, user *discordgo.User) {
	if s == nil || user == nil {
		return
	}
	hub, roles := h.ticketHubRef(), h.rolesRef()

	if h.welcomeChannelID != "" {
		embed := &discordgo.MessageEmbed{
			Title: "👋 Welcome!",
			Description: fmt.Sprintf("Welcome <@%s>! You currently only see a small part of the server. To unlock the rest:\n\n"+
				"**1.** Open an **18+ ID Verification** ticket in %s.\n"+
				"**2.** Complete ID verification with our team in your private ticket.\n"+
				"**3.** Choose your personal roles in %s.\n\n"+
				"We've also sent you a DM with a full walkthrough.", user.ID, hub, roles),
			Color: 0x5865F2,
		}
		_, err := s.ChannelMessageSendComplex(h.welcomeChannelID, &discordgo.MessageSend{
			Content:         fmt.Sprintf("<@%s>", user.ID),
			Embeds:          []*discordgo.MessageEmbed{embed},
			AllowedMentions: &discordgo.MessageAllowedMentions{Users: []string{user.ID}},
		})
		if err != nil {
			h.logger.Warn("failed to post welcome message", "channel_id", h.welcomeChannelID, "user_id", user.ID, "error", err)
		}
	}

	dm, err := s.UserChannelCreate(user.ID)
	if err != nil {
		h.logger.Debug("could not open DM for welcome message", "user_id", user.ID, "error", err)
		return
	}
	dmEmbed := &discordgo.MessageEmbed{
		Title: "👋 Welcome to the server!",
		Description: "You've joined with the **Unverified** role, so only the welcome areas are visible for now. " +
			"Here is how to get full access:",
		Color: 0x5865F2,
		Fields: []*discordgo.MessageEmbedField{
			{Name: "1. Open an ID Verification ticket", Value: fmt.Sprintf("Go to %s and press the **18+ ID Verification** button. A private ticket channel is created just for you and our verification team.", hub)},
			{Name: "2. Complete ID verification", Value: "Follow the instructions in your ticket. Only the verification team can see it, and ID photos are not retained once the review is finished."},
			{Name: "3. Choose your personal roles", Value: fmt.Sprintf("Once approved, visit %s to pick the roles that describe you, such as your DM preference. Please set these so others know how to approach you.", roles)},
			{Name: "Good to know", Value: "Please read the server rules, respect everyone's boundaries and consent, and use `/red` or the 🛑 reaction if you ever need to stop an interaction. Open a support ticket any time if you need help."},
		},
	}
	if _, err := s.ChannelMessageSendComplex(dm.ID, &discordgo.MessageSend{Embeds: []*discordgo.MessageEmbed{dmEmbed}}); err != nil {
		h.logger.Debug("could not send welcome DM (DMs may be closed)", "user_id", user.ID, "error", err)
	}
}
