package sdk

// GESConfig is the console-managed configuration of the GES connector: it polls GLIMPS Email Security for the
// emails it detected and reports each one to the console as an email mitigation. Milestone G0 is read-only: it
// never changes anything in GES.
//
// GES does not embed CommonConnectorConfig: it submits nothing to GLIMPS Malware (GES analyses the attachments
// itself and gives the links to their analyses).
type GESConfig struct {
	GESURL         string   `json:"ges_url" yaml:"ges_url" mapstructure:"ges_url" validate:"required,url" desc:"GES URL (e.g. https://ges.example.glimps.re)"`
	GESUsername    string   `json:"ges_username" yaml:"ges_username" mapstructure:"ges_username" validate:"required" desc:"GES account of the connector (read access to the emails of its client)"`
	GESPassword    string   `json:"ges_password,omitempty" yaml:"ges_password" mapstructure:"ges_password" password:"true" validate:"required" desc:"Password of the GES account"`
	GESNoCertCheck bool     `json:"ges_no_cert_check" yaml:"ges_no_cert_check" mapstructure:"ges_no_cert_check" desc:"Disable certificate check for GES"`
	Verdicts       []string `json:"verdicts" yaml:"verdicts" mapstructure:"verdicts" validate:"dive,oneof=phishing malware suspect spam" desc:"GES verdicts reported to the console (phishing, malware, suspect, spam)"`
	PollInterval   Duration `json:"poll_interval" yaml:"poll_interval" mapstructure:"poll_interval" validate:"min=10000000000,max=3600000000000" desc:"Time between two polls of GES (from 10s to 1h)"`
	Backlog        Duration `json:"backlog" yaml:"backlog" mapstructure:"backlog" validate:"max=2592000000000000" desc:"On the first start, report the detections of this past period (0: only new ones, at most 30 days)"`
	MaxPerPoll     int      `json:"max_per_poll" yaml:"max_per_poll" mapstructure:"max_per_poll" validate:"min=1,max=5000" desc:"Maximum detections reported per verdict and per poll"`
	Debug          bool     `json:"debug" yaml:"debug" mapstructure:"debug" desc:"Enable debug log"`
}

func (c *GESConfig) Strip() any {
	cc := *c
	cc.GESPassword = ""
	return cc
}
