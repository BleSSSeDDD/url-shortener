package analytics

import (
	"testing"

	"github.com/BleSSSeDDD/url-shortener/internal/metrics"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

func TestRecordDoesNotWaitForFullQueue(t *testing.T) {
	tracker := Tracker{queue: make(chan visit, 1)}
	before := testutil.ToFloat64(metrics.VisitsDropped)
	tracker.Record("first")
	tracker.Record("second")
	require.Equal(t, before+1, testutil.ToFloat64(metrics.VisitsDropped))
	event := <-tracker.queue
	require.Equal(t, "first", event.Code)
	require.NotEmpty(t, event.ID)
	require.False(t, event.At.IsZero())
}
