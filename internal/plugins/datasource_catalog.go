package plugins

import (
	"maps"
	"slices"

	"github.com/benwiebe/udb-plugin-library/types"
)

// DatasourceDescriptor is a Core-owned copy of the stable catalog published
// after successful initialization. It remains usable after the instance stops.
type DatasourceDescriptor struct {
	Type               string
	SchedulingFields   map[string]types.SchedulingField
	SupportsScheduling bool
}

func DescribeDatasource(source types.Datasource) DatasourceDescriptor {
	descriptor := DatasourceDescriptor{Type: source.GetType()}
	if scheduling, ok := source.(types.SchedulingDatasource); ok {
		descriptor.SupportsScheduling = true
		descriptor.SchedulingFields = maps.Clone(scheduling.SchedulingFields())
		for name, field := range descriptor.SchedulingFields {
			field.EnumValues = slices.Clone(field.EnumValues)
			descriptor.SchedulingFields[name] = field
		}
	}
	return descriptor
}
