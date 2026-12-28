package poolwire

import (
	"errors"
	"strings"
)

const ManifestAdmissionRoutesHeader = "X-Aiopentool-Admission-Routes"
const ManifestAdmissionRoutesV1 = "admission-routes-v1"

// Routes describe configured public entries; Entries retain physical billing
// proofs. A virtual stage's upstream model is not a second public entry.
func validateAdmissionRoutes(routes []ManifestEntry) error {
	if len(routes) > 8192 {
		return errors.New("pool routing: too many admission routes")
	}
	seen := map[[3]string]bool{}
	for _, route := range routes {
		identity := [3]string{string(route.Pool), route.Provider, route.Model}
		if route.Model == "" || strings.TrimSpace(route.Model) != route.Model ||
			(route.Pool != Owned && route.Pool != Virtual) ||
			(route.Pool == Owned && route.Provider == "") ||
			(route.Pool == Virtual && route.Provider != "") ||
			route.BillingModel != "" || route.PriceRevision != "" || seen[identity] {
			return errors.New("pool routing: invalid admission route")
		}
		seen[identity] = true
	}
	return nil
}
