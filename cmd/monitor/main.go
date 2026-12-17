// Command monitor checks a fixed set of public data sources on demand.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"

	"github.com/uttampandit/webhook-delivery-platform/internal/monitor"
)

func main() { os.Exit(run()) }

func run() int {
	if len(os.Args) != 2 || os.Args[1] != "check" {
		fmt.Fprintln(os.Stderr, "Usage: monitor check")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	checks := monitor.Check(ctx)
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(checks); err != nil {
		return 1
	}
	for _, check := range checks {
		if check.Error != "" {
			return 1
		}
	}
	return 0
}
