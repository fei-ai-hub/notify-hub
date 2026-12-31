package qqbot

import "strconv"

// AccountKey derives the stable bot-bridge runtime key for an account and
// environment. The same account's production and sandbox targets use separate
// keys and connections.
func AccountKey(accountID string, sandbox bool) string {
	return accountID + ":" + strconv.FormatBool(sandbox)
}
