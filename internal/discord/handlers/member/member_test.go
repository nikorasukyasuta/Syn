package member_test

import (
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/bwmarrin/discordgo"

	"syn/internal/discord/cache"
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

func TestMemberJoinHandler_SendVerifiedWelcome_IgnoresGeneralCategoryAndPostsToGeneralText(t *testing.T) {
	t.Parallel()

	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	resCache := cache.NewResourceCache(silentLogger)
	h := member.NewMemberJoinHandler("guild_1", "role_unverified_123", silentLogger)
	h.SetWelcome("ch_welcome", "ch_roles", resCache)

	var mu sync.Mutex
	var postedChannelID string
	var postedBody string

	session, _ := discordgo.New("Bot mock-token")
	session.Client.Transport = common.MockRoundTripper(func(req *http.Request) (*http.Response, error) {
		path := req.URL.Path
		if req.Method == http.MethodGet && strings.HasSuffix(path, "/guilds/guild_1/channels") {
			// Include a Category (type 4) named "General" AND a Text Channel (type 0) named "general"
			body := `[
				{"id":"cat_general","type":4,"name":"General"},
				{"id":"ch_general_text","type":0,"name":"💬・general"},
				{"id":"ch_more_kink_roles","type":0,"name":"🎭・more-kink-roles"},
				{"id":"ch_about_me","type":0,"name":"📖・about-me"}
			]`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     make(http.Header),
			}, nil
		}
		if req.Method == http.MethodPost && strings.Contains(path, "/messages") {
			b, _ := io.ReadAll(req.Body)
			mu.Lock()
			postedChannelID = path
			postedBody = string(b)
			mu.Unlock()
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"id":"msg_1"}`)),
			Header:     make(http.Header),
		}, nil
	})

	h.SendVerifiedWelcome(session, "guild_1", "user_verified_777")

	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(postedChannelID, "/channels/ch_general_text/messages") {
		t.Fatalf("expected second welcome message to be posted in #general text channel (ch_general_text), got path %q", postedChannelID)
	}
	if !strings.Contains(postedBody, "Verified and Joined") {
		t.Errorf("expected second welcome message to announce 'Verified and Joined', got %s", postedBody)
	}
	if !strings.Contains(postedBody, "ch_more_kink_roles") || !strings.Contains(postedBody, "ch_about_me") {
		t.Errorf("expected second welcome message to link ch_more_kink_roles and ch_about_me, got %s", postedBody)
	}
}

func TestMemberJoinHandler_SendVerifiedWelcome_DeduplicatesRapidCalls(t *testing.T) {
	t.Parallel()

	silentLogger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	resCache := cache.NewResourceCache(silentLogger)
	h := member.NewMemberJoinHandler("guild_dedup", "role_unverified_123", silentLogger)
	h.SetWelcome("ch_welcome", "ch_roles", resCache)

	var mu sync.Mutex
	var generalPosts int
	var guildChannelFetches int

	session, _ := discordgo.New("Bot mock-token")
	session.Client.Transport = common.MockRoundTripper(func(req *http.Request) (*http.Response, error) {
		path := req.URL.Path
		if req.Method == http.MethodGet && strings.HasSuffix(path, "/guilds/guild_dedup/channels") {
			mu.Lock()
			guildChannelFetches++
			mu.Unlock()
			body := `[
				{"id":"ch_general_text","type":0,"name":"general"},
				{"id":"ch_more_kink_roles","type":0,"name":"more-kink-roles"},
				{"id":"ch_about_me","type":0,"name":"about-me"}
			]`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     make(http.Header),
			}, nil
		}
		if req.Method == http.MethodPost && strings.Contains(path, "/channels/ch_general_text/messages") {
			mu.Lock()
			generalPosts++
			mu.Unlock()
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"id":"msg_1"}`)),
			Header:     make(http.Header),
		}, nil
	})

	h.SendVerifiedWelcome(session, "guild_dedup", "user_dedup_999")
	h.SendVerifiedWelcome(session, "guild_dedup", "user_dedup_999")

	mu.Lock()
	defer mu.Unlock()
	if generalPosts != 1 {
		t.Fatalf("expected duplicate verified welcome to be suppressed (1 post), got %d", generalPosts)
	}
	if guildChannelFetches != 1 {
		t.Errorf("expected guild channels to be fetched once per welcome, got %d", guildChannelFetches)
	}
}

