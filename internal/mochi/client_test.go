package mochi_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/kevintram/mochicli/internal/mochi"
	"github.com/kevintram/mochicli/internal/mochi/mochitest"
)

func TestListFollowsBookmarks(t *testing.T) {
	s := mochitest.New()
	defer s.Close()
	d := s.AddDeck("Deck", "")
	for range 5 {
		s.AddCard(d, "q")
	}
	cards, err := s.Client().ListCards(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 5 {
		t.Fatalf("got %d cards across pages, want 5", len(cards))
	}
}

func TestRetriesThrottledRequests(t *testing.T) {
	s := mochitest.New()
	defer s.Close()
	d := s.AddDeck("Deck", "")
	s.Throttle.Store(3)
	if _, err := s.Client().GetDeck(context.Background(), d); err != nil {
		t.Fatalf("throttled request did not recover: %v", err)
	}

	s.Throttle.Store(100)
	_, err := s.Client().GetDeck(context.Background(), d)
	if !mochi.IsRateLimited(err) {
		t.Fatalf("got %v, want a rate-limit error after retries run out", err)
	}
}

func TestSerializesConcurrentCalls(t *testing.T) {
	s := mochitest.New()
	defer s.Close()
	d := s.AddDeck("Deck", "")
	c := s.Client()
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.GetDeck(context.Background(), d)
		}()
	}
	wg.Wait()
	if n := s.Concurrent.Load(); n != 0 {
		t.Fatalf("%d requests overlapped; the API allows one at a time", n)
	}
}

func TestValidationErrorsSurfacePerField(t *testing.T) {
	s := mochitest.New()
	defer s.Close()
	d := s.AddDeck("Deck", "")
	id := s.AddCard(d, "q")
	_, err := s.Client().UpdateCard(context.Background(), id, map[string]any{"name": "x"})
	var apiErr *mochi.Error
	if !errors.As(err, &apiErr) || apiErr.Status != 422 || len(apiErr.Fields["name"]) == 0 {
		t.Fatalf("got %v, want a 422 with a message for field name", err)
	}
}
