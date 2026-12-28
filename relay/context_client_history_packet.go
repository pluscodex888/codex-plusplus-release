package relay

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
)

// Only a valid packet that exceeds the reader's wire budget permits local
// representation recovery. Authentication and cycle-validation failures do not.
var errClientHistoryPacketCapacity = fmt.Errorf("client history packet exceeds reader transport limit: %w", contextcompact.ErrClientCycleConflict)

// A valid codec payload is not necessarily a readable client request: the
// encrypted/base64 transport adds bytes beyond the codec's payload bound.
// Check the actual smallest input array before offering it as a saved window.
// This helper neither changes the cycle nor obtains any dispatch permission.
func sealClientHistoryPacket(userID int, key []byte, cycle contextcompact.ClientCycle) (contextcompact.Object, error) {
	packet, err := (contextcompact.Codec{Key: key}).SealClientCycle(userID, cycle)
	if err != nil {
		return nil, err
	}
	wire, err := common.Marshal([]contextcompact.Object{packet})
	if err != nil {
		return nil, err
	}
	if len(wire) > clientHistoryInputMaxBytes {
		return nil, errClientHistoryPacketCapacity
	}
	return packet, nil
}
