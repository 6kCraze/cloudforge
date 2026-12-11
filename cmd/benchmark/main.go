// benchmark is opt-in developer tooling. It is never called by application startup.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/6kCraze/cloudforge/internal/benchmark"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := benchmark.Execute(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "Benchmark stopped:", err)
		os.Exit(1)
	}
}
