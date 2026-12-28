package cmd

import (
	"time"

	"github.com/spf13/cobra"
)

// pollDelay is the wait before the next status check: a second at first, then
// 5% of the time already waited, never above limit. Short runs return at once,
// long ones are not hammered.
func pollDelay(elapsed, limit time.Duration) time.Duration {
	return min(max(elapsed/20, time.Second), limit)
}

func pollFlag(c *cobra.Command) {
	c.Flags().DurationVar(&pollEvery, "poll", 10*time.Second, "longest wait between status checks (they start 1s apart and slow down)")
}
