package model

// AgentReferralAccountID uses the existing account identity contract shared
// with agent quota credits and redemption binding. Native aff codes are unrelated.
func AgentReferralAccountID(user *User) string { return canonicalAgentQuotaCreditAccount(user) }
