package main

import "wememo/internal/session"

// MacPermissionsStatus and KeyExtractActionResult alias session's canonical types
// to preserve stable MyGo TypeScript bindings.
type (
	MacPermissionsStatus   = session.MacPermissionsStatus
	KeyExtractActionResult = session.KeyExtractActionResult
)
