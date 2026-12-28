package config

// PoolExecutionConfig is a server-controlled opt-in, separate from editable
// model bindings. Key bytes never appear in provider or routing responses.
type PoolExecutionConfig struct {
	Enabled        bool   `yaml:"enabled" json:"enabled"`
	KeyID          string `yaml:"key-id" json:"key-id"`
	SecretFile     string `yaml:"secret-file" json:"-"`
	BillingBaseURL string `yaml:"billing-base-url" json:"billing-base-url"`
	// Optional fixed private TCP destination for accounting only. URL, Host and
	// TLS certificate verification continue to use BillingBaseURL.
	BillingConnectAddress string `yaml:"billing-connect-address,omitempty" json:"billing-connect-address,omitempty"`
	HealthFile            string `yaml:"health-file" json:"health-file"`
	PriceCatalogURL       string `yaml:"price-catalog-url,omitempty" json:"price-catalog-url,omitempty"`
	CatalogKeyFile        string `yaml:"catalog-key-file,omitempty" json:"-"`
}
