package api

type NamedReferenceVersion struct {
	Name   string `json:"name" minLength:"1" maxLength:"128"`
	Digest string `json:"digest" pattern:"^sha256:[a-f0-9]{64}$"`
}

type DeleteRepositoryNamedReferencesRequest struct {
	RecoveryDays int                     `json:"recoveryDays,omitempty" minimum:"0" maximum:"30" doc:"Require the previewed recovery period for the whole batch. Omit for permanent removal."`
	Subject      string                  `json:"subject" minLength:"1" maxLength:"255" doc:"Name of the artifact that owns the mutable references"`
	Items        []NamedReferenceVersion `json:"items" minItems:"1" maxItems:"20"`
}
