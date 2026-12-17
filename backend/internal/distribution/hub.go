package distribution

import (
	"context"
	"sync"

	"github.com/feature-flag-platform/backend/internal/cache"
	"github.com/feature-flag-platform/backend/internal/domain"
	"github.com/feature-flag-platform/backend/internal/metrics"
	"github.com/google/uuid"
)

// Client represents a connected SSE subscriber for a single environment.
type Client struct {
	ID    string
	EnvID string
	Ch    chan domain.ConfigUpdateEvent
}

// Hub fans out config update events from Redis/in-memory pubsub to connected SSE SDK streams.
type Hub struct {
	mu      sync.RWMutex
	clients map[string]map[string]*Client // envID -> clientID -> Client
	cache   cache.ConfigCache
}

// NewHub creates a new distribution Hub.
func NewHub(c cache.ConfigCache) *Hub {
	return &Hub{
		clients: make(map[string]map[string]*Client),
		cache:   c,
	}
}

// Start listens for ConfigUpdateEvents from the ConfigCache and fans them out to SSE clients.
func (h *Hub) Start(ctx context.Context) {
	events, cancel := h.cache.SubscribeConfigUpdates(ctx)
	go func() {
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-events:
				if !ok {
					return
				}
				h.broadcast(ev)
			}
		}
	}()
}

// Subscribe registers an SSE client for an environment.
func (h *Hub) Subscribe(envID string) (*Client, func()) {
	c := &Client{
		ID:    uuid.NewString(),
		EnvID: envID,
		Ch:    make(chan domain.ConfigUpdateEvent, 32),
	}
	h.mu.Lock()
	if h.clients[envID] == nil {
		h.clients[envID] = make(map[string]*Client)
	}
	h.clients[envID][c.ID] = c
	h.mu.Unlock()
	metrics.ActiveSSEClients.Inc()

	unsubscribe := func() {
		h.mu.Lock()
		if envMap, ok := h.clients[envID]; ok {
			if _, exists := envMap[c.ID]; exists {
				delete(envMap, c.ID)
				close(c.Ch)
				metrics.ActiveSSEClients.Dec()
			}
			if len(envMap) == 0 {
				delete(h.clients, envID)
			}
		}
		h.mu.Unlock()
	}
	return c, unsubscribe
}

// ClientCount returns the number of currently connected SSE clients.
func (h *Hub) ClientCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	total := 0
	for _, m := range h.clients {
		total += len(m)
	}
	return total
}

func (h *Hub) broadcast(ev domain.ConfigUpdateEvent) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if ev.EnvironmentID == "" {
		for _, envMap := range h.clients {
			for _, client := range envMap {
				sendNonBlocking(client.Ch, ev)
			}
		}
		return
	}
	for _, client := range h.clients[ev.EnvironmentID] {
		sendNonBlocking(client.Ch, ev)
	}
}

func sendNonBlocking(ch chan domain.ConfigUpdateEvent, ev domain.ConfigUpdateEvent) {
	select {
	case ch <- ev:
	default:
		// Slow consumer: drop oldest message to keep stream non-blocking
		select {
		case <-ch:
		default:
		}
		select {
		case ch <- ev:
		default:
		}
	}
}
