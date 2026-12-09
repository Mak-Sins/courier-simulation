package delivery

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"
)

func StableTransitionID(
	driverID string,
	expectedState DriverState,
	expectedStateVersion int64,
	targetState DriverState,
	occurredAt time.Time,
) string {
	identity := fmt.Sprintf(
		"transition\x00%s\x00%s\x00%d\x00%s\x00%s",
		driverID,
		expectedState,
		expectedStateVersion,
		targetState,
		occurredAt.UTC().Truncate(time.Millisecond).Format(time.RFC3339Nano),
	)
	hash := sha256.Sum256([]byte(identity))
	return "transition-" + hex.EncodeToString(hash[:16])
}

func StableCompletionEventID(assignmentID string) string {
	hash := sha256.Sum256([]byte("completion\x00" + assignmentID))
	return "completion-" + hex.EncodeToString(hash[:16])
}
