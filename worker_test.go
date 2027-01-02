package main

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"os"
	"testing"
)

func TestWorkerOwnership(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set TEST_POSTGRES_DSN")
	}
	first, err := claimWorker(dsn)
	require.NoError(t, err)
	defer first.Close(t.Context())
	reader, err := claimJob(dsn, 2)
	require.NoError(t, err)
	defer reader.Close(t.Context())
	_, err = claimJob(dsn, 2)
	require.Error(t, err)
	_, err = claimWorker(dsn)
	require.Error(t, err)
	require.NoError(t, first.Close(t.Context()))
	next, err := claimWorker(dsn)
	require.NoError(t, err)
	require.NoError(t, next.Close(t.Context()))
}

func TestJobDrain(t *testing.T) {
	var gate common.JobGate
	require.True(t, gate.Begin())
	stopped := make(chan struct{})
	go func() { gate.Drain(); close(stopped) }()
	for gate.Begin() {
		gate.Done()
	}
	select {
	case <-stopped:
		t.Fatal("in-flight job lost")
	default:
	}
	gate.Done()
	<-stopped
	assert.False(t, gate.Begin())
}
