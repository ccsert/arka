package api

type RepositoryFormatConfig struct {
	RepodataDepth               *int                    `json:"repodataDepth,omitempty" minimum:"0" maximum:"5" doc:"YUM directory depth above repodata (default 0)"`
	APTSignatureRefreshSeconds  *int                    `json:"aptSignatureRefreshSeconds,omitempty" minimum:"0" maximum:"604800" doc:"APT refresh interval in seconds (0 disables, enabled range 60–604800)"`
	APTSignatureValiditySeconds *int                    `json:"aptSignatureValiditySeconds,omitempty" minimum:"0" maximum:"2592000" doc:"APT Release validity in seconds (0 selects the default for an enabled interval)"`
	Distribution                *string                 `json:"distribution,omitempty" doc:"APT distribution"`
	Distributions               *[]string               `json:"distributions,omitempty" doc:"APT distributions"`
	Components                  *[]string               `json:"components,omitempty" doc:"APT components"`
	Architectures               *[]string               `json:"architectures,omitempty" doc:"APT architectures"`
	OHPMPublishKeys             *[]RepositoryPublishKey `json:"ohpmPublishKeys,omitempty" maxItems:"64" doc:"Replace the OHPM signed publication bindings (platform admin only)"`
}

type RepositoryPublishKey struct {
	PublishID string `json:"publishId" minLength:"1" maxLength:"64"`
	UserID    string `json:"userId" format:"uuid"`
	PublicKey string `json:"publicKey" minLength:"1" maxLength:"8192" doc:"RSA public key in PEM or OpenSSH format"`
}
