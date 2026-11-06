package member_test

import (
	"io"
	"log/slog"
	"net/http"
	"testing"

	"github.com/bwmarrin/discordgo"

	"syn/internal/discord/handlers/common"
	"syn/internal/discord/handlers/member"
)

func TestMemberJoinHandler_HandleGuildMemberAdd(t *testing.T) {
	t.Parallel()

	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	session := common.NewMockSessionWithResponse(http.StatusOK, `{}`)

	h := member.NewMemberJoinHandler("guild_1", "role_unverified_123", silentLogger)

	// 1. Success case: regular human user joins configured guild
	h.HandleGuildMemberAdd(session, &discordgo.GuildMemberAdd{
		Member: &discordgo.Member{
			GuildID: "guild_1",
			User: &discordgo.User{
				ID:       "user_human",
				Username: "newbie",
				Bot:      false,
			},
		},
	})

	// 2. Bot account joins -> should be ignored
	h.HandleGuildMemberAdd(session, &discordgo.GuildMemberAdd{
		Member: &discordgo.Member{
			GuildID: "guild_1",
			User: &discordgo.User{
				ID:       "bot_app",
				Username: "helper_bot",
				Bot:      true,
			},
		},
	})

	// 3. Different guild joins -> should be ignored
	h.HandleGuildMemberAdd(session, &discordgo.GuildMemberAdd{
		Member: &discordgo.Member{
			GuildID: "other_guild",
			User: &discordgo.User{
				ID:       "user_other",
				Username: "stranger",
				Bot:      false,
			},
		},
	})

	// 4. Missing unverified role ID -> graceful return without crash
	hNoRole := member.NewMemberJoinHandler("guild_1", "", silentLogger)
	hNoRole.HandleGuildMemberAdd(session, &discordgo.GuildMemberAdd{
		Member: &discordgo.Member{
			GuildID: "guild_1",
			User: &discordgo.User{
				ID:  "user_human_2",
				Bot: false,
			},
		},
	})

	// 5. Nil check
	h.HandleGuildMemberAdd(session, nil)
}

func TestMemberJoinHandler_SyncUnassignedMembers(t *testing.T) {
	t.Parallel()

	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	session := common.NewMockSessionWithResponse(http.StatusOK, `[]`)

	h := member.NewMemberJoinHandler("guild_1", "role_unverified_123", silentLogger)
	if err := h.SyncUnassignedMembers(session, "role_verified_123"); err != nil {
		t.Fatalf("expected nil error, got: %v", err)
	}

	hEmpty := member.NewMemberJoinHandler("", "", silentLogger)
	if err := hEmpty.SyncUnassignedMembers(session, ""); err != nil {
		t.Fatalf("expected nil error, got: %v", err)
	}
}

func TestMemberJoinHandler_AssignsJoinAskToDMRoleAndMatchesNames(t *testing.T) {
	t.Parallel()

	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	session := common.NewMockSessionWithResponse(http.StatusOK, `{}`)

	h := member.NewMemberJoinHandler("guild_1", "role_unverified_123", silentLogger)
	h.SetJoinAskToDMRole("role_join_ask_to_dm_456")

	h.HandleGuildMemberAdd(session, &discordgo.GuildMemberAdd{
		Member: &discordgo.Member{
			GuildID: "guild_1",
			User: &discordgo.User{
				ID:       "user_new_member",
				Username: "newcomer",
				Bot:      false,
			},
		},
	})

	for _, name := range []string{"Ask To DM", "ask to dm", "DM's Open", "DMs Open", "DM's Closed", "DMs Closed"} {
		if !common.IsDMPreferenceRoleName(name) {
			t.Fatalf("expected %q to be recognized as a DM preference role name", name)
		}
	}
	if common.IsDMPreferenceRoleName("Verified") {
		t.Fatal("did not expect 'Verified' to be recognized as a DM preference role name")
	}
}

