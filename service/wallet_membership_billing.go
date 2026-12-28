package service

import relaycommon "github.com/QuantumNous/new-api/relay/common"

// A grant belongs to one admitted model. Copying RelayInfo for a fallback to
// another model cannot carry its free entitlement across model boundaries.
func WalletMembershipRequestFree(info *relaycommon.RelayInfo) bool {
	return info != nil && info.WalletMemberFreeModel != "" && info.WalletMemberFreeModel == info.OriginModelName
}

func applyWalletMembershipCharge(info *relaycommon.RelayInfo, quota int) int {
	if WalletMembershipRequestFree(info) {
		if quota > 0 {
			info.WalletMemberNominalQuota = quota
		}
		return 0
	}
	return quota
}
