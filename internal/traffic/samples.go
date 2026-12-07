package traffic

import (
	"encoding/json"
	"fmt"

	monitorsdk "github.com/ads-iscte-rg-ja/monitor-go-sdk"
)

// messages are what a small shop would log at each level. INFO is the app's
// routine logs; the rest are its errors.
var messages = map[string][]string{
	monitorsdk.LevelInfo: {
		"GET /orders answered in %d ms",
		"checkout completed in %d ms",
		"stock synchronised in %d ms",
	},
	monitorsdk.LevelWarn: {
		"payment gateway slow to answer (%d ms)",
		"%d product pages served without cache",
		"retrying the inventory service after %d ms",
	},
	monitorsdk.LevelError: {
		"order %d failed: card declined",
		"could not send the confirmation email for order %d",
		"inventory service answered 502 for item %d",
	},
	monitorsdk.LevelCritical: {
		"database connection pool exhausted (%d requests waiting)",
		"payment provider unreachable for %d seconds",
	},
	monitorsdk.LevelPanic: {
		"checkout worker %d reached an impossible state (simulated: the app keeps running)",
	},
}

const sampleStack = "main.checkout(0xc000012345)\n\t/app/checkout.go:42 +0x1d\nmain.(*worker).run()\n\t/app/worker.go:18 +0x55"

// sample returns the n-th record of a level: a message, metadata and, for
// CRITICAL and PANIC, a stack trace for central to show.
func sample(level string, n int) (string, monitorsdk.ErrorDetails) {
	choices := messages[level]
	if len(choices) == 0 {
		choices = []string{"record %d"}
	}
	message := fmt.Sprintf(choices[n%len(choices)], 10+(n*37)%490)
	kind := "error"
	if level == monitorsdk.LevelInfo {
		kind = "routine"
	}
	metadata, err := json.Marshal(map[string]any{"source": "monitor-demo", "kind": kind, "sequence": n})
	if err != nil { // a map of strings and an int always encodes
		metadata = nil
	}
	details := monitorsdk.ErrorDetails{Metadata: metadata}
	if level == monitorsdk.LevelCritical || level == monitorsdk.LevelPanic {
		stack := sampleStack
		details.StackTrace = &stack
	}
	return message, details
}

// severity is a level's position in monitorsdk.Levels: 0 is the least severe.
func severity(level string) int {
	for i, candidate := range monitorsdk.Levels {
		if candidate == level {
			return i
		}
	}
	return 0
}
