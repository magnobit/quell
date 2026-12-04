// Copyright 2026 Magnobit, Inc. All rights reserved.

package bench

import "encoding/json"

// RunLocal is the command entry. It runs the versioned suite.
func RunLocal() Report { return RunSuite() }

// JSON renders a report.
func JSON(rep Report) ([]byte, error) {
	return json.MarshalIndent(rep, "", "  ")
}
