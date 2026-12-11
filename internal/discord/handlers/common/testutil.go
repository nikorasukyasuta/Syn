package common

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"

	"syn/internal/domain"
)

// MockRoundTripper allows mocking HTTP responses for discordgo client in tests.
type MockRoundTripper func(req *http.Request) (*http.Response, error)

func (m MockRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return m(req)
}

// NewMockSession creates a discordgo.Session with a mock HTTP transport.
func NewMockSession(fn func(req *http.Request) (*http.Response, error)) *discordgo.Session {
	s, _ := discordgo.New("Bot mock_token")
	s.Client.Transport = MockRoundTripper(fn)
	return s
}

// NewMockSessionWithResponse creates a discordgo.Session returning a static status code and response body.
func NewMockSessionWithResponse(statusCode int, respBody string) *discordgo.Session {
	s, _ := discordgo.New("Bot mock-token")
	s.Client.Transport = MockRoundTripper(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: statusCode,
			Body:       io.NopCloser(strings.NewReader(respBody)),
			Header:     make(http.Header),
		}, nil
	})
	return s
}

// MockFlashRepo implements service.FlashRepository for testing.
type MockFlashRepo struct {
	Mu       sync.Mutex
	Configs  map[string]*domain.FlashChannelConfig
	Messages map[string]*domain.FlashMessage
}

// NewMockFlashRepo creates a new in-memory MockFlashRepo.
func NewMockFlashRepo() *MockFlashRepo {
	return &MockFlashRepo{
		Configs:  make(map[string]*domain.FlashChannelConfig),
		Messages: make(map[string]*domain.FlashMessage),
	}
}

func (m *MockFlashRepo) SaveChannelConfig(ctx context.Context, cfg *domain.FlashChannelConfig) error {
	m.Mu.Lock()
	defer m.Mu.Unlock()
	m.Configs[cfg.ChannelID] = cfg
	return nil
}

func (m *MockFlashRepo) GetChannelConfig(ctx context.Context, guildID, channelID string) (*domain.FlashChannelConfig, error) {
	m.Mu.Lock()
	defer m.Mu.Unlock()
	return m.Configs[channelID], nil
}

func (m *MockFlashRepo) ListChannelConfigs(ctx context.Context, guildID string) ([]*domain.FlashChannelConfig, error) {
	m.Mu.Lock()
	defer m.Mu.Unlock()
	var list []*domain.FlashChannelConfig
	for _, c := range m.Configs {
		list = append(list, c)
	}
	return list, nil
}

func (m *MockFlashRepo) DeleteChannelConfig(ctx context.Context, guildID, channelID string) error {
	m.Mu.Lock()
	defer m.Mu.Unlock()
	delete(m.Configs, channelID)
	return nil
}

func (m *MockFlashRepo) SavePendingMessage(ctx context.Context, msg *domain.FlashMessage) error {
	m.Mu.Lock()
	defer m.Mu.Unlock()
	m.Messages[msg.MessageID] = msg
	return nil
}

func (m *MockFlashRepo) DeletePendingMessage(ctx context.Context, channelID, messageID string) error {
	m.Mu.Lock()
	defer m.Mu.Unlock()
	delete(m.Messages, messageID)
	return nil
}

func (m *MockFlashRepo) ListExpiredMessages(ctx context.Context, before time.Time) ([]*domain.FlashMessage, error) {
	m.Mu.Lock()
	defer m.Mu.Unlock()
	var list []*domain.FlashMessage
	for _, msg := range m.Messages {
		if msg.DeleteAt.Before(before) {
			list = append(list, msg)
		}
	}
	return list, nil
}

func (m *MockFlashRepo) ListPendingMessages(ctx context.Context) ([]*domain.FlashMessage, error) {
	m.Mu.Lock()
	defer m.Mu.Unlock()
	var list []*domain.FlashMessage
	for _, msg := range m.Messages {
		list = append(list, msg)
	}
	return list, nil
}

func (m *MockFlashRepo) HasMessage(id string) bool {
	m.Mu.Lock()
	defer m.Mu.Unlock()
	return m.Messages[id] != nil
}
