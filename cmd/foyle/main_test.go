//go:build unix

package main

import (
	"context"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNotifyContextCause(t *testing.T) {
	ctx, stop := notifyContext(syscall.SIGUSR1)
	defer stop()

	require.NoError(t, syscall.Kill(syscall.Getpid(), syscall.SIGUSR1))
	<-ctx.Done()
	require.Equal(t, interrupted{syscall.SIGUSR1}, context.Cause(ctx))
}

func TestNotifyContextStop(t *testing.T) {
	ctx, stop := notifyContext(syscall.SIGUSR1)
	stop()
	<-ctx.Done()
	require.ErrorIs(t, context.Cause(ctx), context.Canceled)
}
