package lifecycle

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestCleanupContinuesInReverseOrderAndKeepsErrors(t *testing.T) {
	poolErr := errors.New("pool close failed")
	rpcErr := errors.New("RPC close failed")
	var order []string
	var cleanup Cleanup
	cleanup.Add(func() error { order = append(order, "pool"); return poolErr })
	cleanup.Add(func() error { order = append(order, "RPC"); return rpcErr })
	cleanup.Add(func() error { order = append(order, "listener"); return nil })
	err := errors.Join(context.Canceled, cleanup.Close())
	for _, cause := range []error{context.Canceled, rpcErr, poolErr} {
		if !errors.Is(err, cause) {
			t.Errorf("lost cause %v in %v", cause, err)
		}
	}
	if !reflect.DeepEqual(order, []string{"listener", "RPC", "pool"}) {
		t.Fatalf("order=%v", order)
	}
	if err := cleanup.Close(); err != nil || len(order) != 3 {
		t.Fatalf("second cleanup=%v order=%v", err, order)
	}
}
