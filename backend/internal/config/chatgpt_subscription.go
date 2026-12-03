package config

// ChatGPTSubscriptionConfig enables the separate Sign in with ChatGPT flow.
// Operators must confirm their deployment is eligible before enabling it.
type ChatGPTSubscriptionConfig struct {
	Enabled bool `mapstructure:"enabled"`
}
