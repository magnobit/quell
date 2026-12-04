// Copyright 2026 Magnobit, Inc. All rights reserved.

package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := newRootCmd().ExecuteContext(ctx); err != nil {
		var status commandExit
		if errors.As(err, &status) {
			os.Exit(status.code)
		}
		os.Exit(1)
	}
}
