package api

import (
	"reflect"

	"github.com/danielgtaylor/huma/v2"
)

type ListRepositoriesInput struct {
	Format    string           `query:"format" doc:"Filter by format name"`
	Type      string           `query:"type" enum:",hosted,proxy,group" doc:"Filter by repository type"`
	Query     string           `query:"q" maxLength:"256" doc:"Case-insensitive substring in the name, format, type or description"`
	Access    string           `query:"access" enum:",public,private" doc:"Filter by anonymous read access"`
	Limit     int              `query:"limit" minimum:"1" maximum:"200" doc:"Page size. Omitting limit and offset returns all matching repositories"`
	Offset    RepositoryOffset `query:"offset" minimum:"0" doc:"Visible repositories to skip. Defaults to a page size of 50 when limit is omitted"`
	Sort      string           `query:"sort" enum:",name,assets,size,quota" doc:"Sort by name or visible repository usage"`
	Direction string           `query:"direction" enum:",asc,desc" doc:"Sort direction, ascending by default"`
	SkipStats bool             `query:"skipStats" doc:"Skip repository usage fields, leaving their values zero"`
}

// RepositoryOffset distinguishes an omitted offset from an explicit first page.
type RepositoryOffset struct {
	Value int
	IsSet bool
}

func (o *RepositoryOffset) Receiver() reflect.Value      { return reflect.ValueOf(&o.Value).Elem() }
func (o *RepositoryOffset) OnParamSet(isSet bool, _ any) { o.IsSet = isSet }

func (RepositoryOffset) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{Type: huma.TypeInteger, Format: "int64"}
}
