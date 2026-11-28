package api

type Nexus3CompatRoute struct {
	Method string `json:"method"`
	Path   string `json:"path" doc:"Compatibility route template"`
}

type Nexus3CompatStatusResponse struct {
	Enabled bool                `json:"enabled"`
	Routes  []Nexus3CompatRoute `json:"routes" doc:"Active compatibility routes; empty while disabled"`
}
