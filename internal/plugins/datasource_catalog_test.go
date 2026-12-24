package plugins

import (
	"github.com/benwiebe/udb-plugin-library/types"
	"testing"
)

type descriptorTestSource struct {
	fakeDatasource
	fields map[string]types.SchedulingField
}

func (d *descriptorTestSource) SchedulingFields() map[string]types.SchedulingField { return d.fields }
func (*descriptorTestSource) SchedulingFacts() map[string]types.SchedulingFact     { return nil }

func TestDescribeDatasourceCopiesCatalog(t *testing.T) {
	source := &descriptorTestSource{fakeDatasource: fakeDatasource{dsType: "example/v1"}, fields: map[string]types.SchedulingField{"phase": {EnumValues: []string{"idle", "active"}}}}
	descriptor := DescribeDatasource(source)
	source.fields["phase"].EnumValues[0] = "changed"
	delete(source.fields, "phase")
	if descriptor.Type != "example/v1" || !descriptor.SupportsScheduling || descriptor.SchedulingFields["phase"].EnumValues[0] != "idle" {
		t.Fatalf("catalog did not remain stable: %+v", descriptor)
	}
}
