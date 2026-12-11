package libs

import (
	"context"
	"strconv"
	"sync"
	"testing"

	"github.com/funxdofficial/golang-module-jaeger/tracing"
	"github.com/funxdofficial/golang-module-syslog/logger"
)

// Banyak goroutine menulis ke satu operasi sementara operasi itu di-Finish dan libs
// di-Shutdown: tidak boleh panic, dan bersih di bawah -race.
func TestConcurrentLogFinishShutdown(t *testing.T) {
	finish := start(t, logger.LoggerConfig{})
	op := GetTracing().Operation(context.Background(),
		tracing.NewInteractionName("root"), tracing.NewInteractionTypeType("t"))
	ctx := op.Context()

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				op.Info("g", strconv.Itoa(i))
				op.Tag("k", "v")
				GetTracing().ErrorCtx(ctx, "g%d i%d", g, i)
				child := GetTracing().Operation(ctx,
					tracing.NewInteractionName("child"), tracing.NewInteractionTypeType("t"))
				child.Warning("c", "w")
				child.Finish()
				child.Finish()
				if g == 0 && i == 100 {
					op.Finish()
				}
				if g == 1 && i == 150 {
					_ = Shutdown(context.Background())
				}
			}
		}(g)
	}
	wg.Wait()
	op.Finish()
	finish()
}

func TestNilAndZeroValuesDoNotPanic(t *testing.T) {
	var nilOp *Operation
	for _, o := range []*Operation{nilOp, {}} {
		o.Info("s", "m")
		o.Error("s", "m")
		o.Warning("s", "m")
		o.Debug("s", "m")
		o.Tag("k", "v")
		o.Finish()
		if o.Context() == nil {
			t.Fatal("Context() nil")
		}
	}
	var nilCtx context.Context
	var nilTracing *Tracing
	nilTracing.InfoCtx(nilCtx, "x %d", 1)
	GetTracing().ErrorCtx(nilCtx, "x")
	op := GetTracing().Operation(nilCtx, tracing.NewInteractionName(""), tracing.NewInteractionTypeType(""))
	op.Finish()
	_ = Shutdown(nilCtx)
}
