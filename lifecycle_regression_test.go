package tenancy

import (
	"context"
	"testing"
	"time"
)

func TestOpenPanicReleasesReservation(t *testing.T) {
	p := newPool(1)
	started := make(chan struct{})
	unblock := make(chan struct{})
	panicked := make(chan any, 1)
	go func() {
		defer func() { panicked <- recover() }()
		_, _, _ = p.acquire(context.Background(), "a", func() (*handles, error) {
			close(started)
			<-unblock
			panic("open failed")
		})
	}()
	<-started
	waiter := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		waiter <- p.exclusive(ctx, "b", func() error { return nil })
	}()
	close(unblock)
	if got := <-panicked; got != "open failed" {
		t.Fatalf("panic = %v", got)
	}
	if err := <-waiter; err != nil {
		t.Fatalf("waiting operation: %v", err)
	}
	if err := p.close(context.Background()); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func TestNilOpenHandlesReleasesReservation(t *testing.T) {
	p := newPool(1)
	if _, _, err := p.acquire(context.Background(), "a", func() (*handles, error) { return nil, nil }); err == nil {
		t.Fatal("expected an error for nil handles")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := p.exclusive(ctx, "b", func() error { return nil }); err != nil {
		t.Fatalf("reservation was not released: %v", err)
	}
	if err := p.close(ctx); err != nil {
		t.Fatalf("close: %v", err)
	}
}
