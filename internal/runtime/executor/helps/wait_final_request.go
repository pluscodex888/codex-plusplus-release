package helps

import (
	"github.com/router-for-me/CLIProxyAPI/v7/internal/clientcompat"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/summarywire"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/translator/canonical"
	responses "github.com/router-for-me/CLIProxyAPI/v7/internal/translator/openai/openai/responses"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/waitcompat"
	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
)

func BeginWaitFinalAttempt(opts ce.Options, payload []byte, provider, model, authID string) *waitcompat.FinalAttempt {
	if opts.Alt != "" || opts.Headers.Get(summarywire.RequestHeader) != "" {
		return nil
	}
	return waitcompat.BeginFinalAttempt(opts.Metadata, payload, provider, model, authID)
}

// WaitChatNames selects identities only from the actual converter's declared
// catalog. Duplicate mappings stay duplicated so the strict binder rejects them.
func WaitChatNames(declared []clientcompat.WaitWireName, source []byte, useCanonical bool) []clientcompat.WaitWireName {
	wanted := make(map[[2]string]bool)
	for _, name := range declared {
		wanted[[2]string{name.Namespace, name.Name}] = true
	}
	var names []clientcompat.WaitWireName
	add := func(namespace, name, wire string) {
		if wanted[[2]string{namespace, name}] {
			names = append(names, clientcompat.WaitWireName{Namespace: namespace, Name: name, WireName: wire})
		}
	}
	if useCanonical {
		for _, name := range canonical.DeclaredChatNames(source) {
			add(name.Namespace, name.Name, name.WireName)
		}
	} else {
		for _, name := range responses.DeclaredChatNames(source) {
			add(name.Namespace, name.Name, name.WireName)
		}
	}
	return names
}

func BindWaitChatAttempt(attempt *waitcompat.FinalAttempt, source, converted []byte, useCanonical bool) {
	if attempt != nil {
		waitcompat.BindFinalAttemptNames(attempt, converted, WaitChatNames(waitcompat.DeclaredFinalNames(attempt), source, useCanonical))
	}
}

func PreparedWaitFinalMetadata(metadata map[string]any, original, prepared []byte) map[string]any {
	schema, _ := clientcompat.CaptureWaitRequestPlan(original)
	if schema == nil {
		return waitcompat.WithPreparedFinalPlan(metadata, original, prepared, nil)
	}
	return waitcompat.WithPreparedFinalPlan(metadata, original, prepared, WaitChatNames(schema.DeclaredNames(), original, true))
}
