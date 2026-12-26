package scheduler

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/benwiebe/udb-core/internal/config"
	"github.com/benwiebe/udb-core/internal/plugins"
	"github.com/benwiebe/udb-plugin-library/types"
)

type condition struct {
	source     int
	datasource string
	field      string
	expected   any
	operator   comparisonOperator
	children   []condition
	any        bool
}

type schedulingSource struct {
	index  int
	fields map[string]types.SchedulingField
	loaded bool
}

type comparisonOperator string

const (
	compareEqual   comparisonOperator = "equals"
	compareAtMost  comparisonOperator = "lte"
	compareAtLeast comparisonOperator = "gte"
)

type schedulingSources struct {
	catalog     map[string]schedulingSourceInfo
	resolved    map[string]schedulingSource
	providers   []types.SchedulingDatasource
	providerIDs []string
}

type schedulingSourceInfo struct {
	count    int
	loaded   bool
	fields   map[string]types.SchedulingField
	supports bool
	started  types.SchedulingDatasource
}

func schedulingCatalog(configured config.DatasourcesConfig, loaded, started map[string]types.Datasource) map[string]schedulingSourceInfo {
	descriptors := make(map[string]plugins.DatasourceDescriptor, len(loaded))
	for id, source := range loaded {
		descriptors[id] = plugins.DescribeDatasource(source)
	}
	return schedulingCatalogFromDescriptors(configured, descriptors, started)
}

func schedulingCatalogFromDescriptors(configured config.DatasourcesConfig, descriptors map[string]plugins.DatasourceDescriptor, started map[string]types.Datasource) map[string]schedulingSourceInfo {
	catalog := make(map[string]schedulingSourceInfo, len(configured))
	for _, source := range configured {
		info := catalog[source.Id]
		info.count++
		catalog[source.Id] = info
	}
	for id, info := range catalog {
		if info.count != 1 {
			continue
		}
		descriptor, exists := descriptors[id]
		info.loaded = exists
		info.supports = descriptor.SupportsScheduling
		if descriptor.SupportsScheduling {
			info.fields = maps.Clone(descriptor.SchedulingFields)
			for name, field := range info.fields {
				field.EnumValues = slices.Clone(field.EnumValues)
				info.fields[name] = field
			}
		}
		info.started, _ = started[id].(types.SchedulingDatasource)
		catalog[id] = info
	}
	return catalog
}

func (s *schedulingSources) resolve(id string) (schedulingSource, error) {
	if source, exists := s.resolved[id]; exists {
		return source, nil
	}
	info := s.catalog[id]
	switch info.count {
	case 0:
		return schedulingSource{}, fmt.Errorf("unknown datasource %q", id)
	case 1:
	default:
		return schedulingSource{}, fmt.Errorf("duplicate datasource id %q", id)
	}
	source := schedulingSource{index: -1, fields: info.fields, loaded: info.loaded}
	if info.loaded && !info.supports {
		return source, fmt.Errorf("datasource %q does not expose scheduling facts", id)
	}
	if info.started != nil {
		source.index = len(s.providers)
		s.providers = append(s.providers, info.started)
		s.providerIDs = append(s.providerIDs, id)
	}
	s.resolved[id] = source
	return source, nil
}

func readSchedulingFacts(sources []types.SchedulingDatasource, facts []datasourceFacts) {
	for i, source := range sources {
		facts[i] = datasourceFacts{current: source.SchedulingFacts(), previous: facts[i].current}
	}
}

func compileCondition(cfg config.ConditionConfig, resolve func(string) (schedulingSource, error)) (condition, error) {
	if cfg.All != nil || cfg.Any != nil {
		if (cfg.All != nil && cfg.Any != nil) || cfg.Datasource != "" || cfg.Field != "" ||
			cfg.Equals != nil || cfg.LTE != nil || cfg.GTE != nil {
			return condition{}, fmt.Errorf("use exactly one comparison, all group, or any group")
		}
		group, name := cfg.All, "all"
		if cfg.Any != nil {
			group, name = cfg.Any, "any"
		}
		if len(*group) == 0 {
			return condition{}, fmt.Errorf("%s must contain at least one condition", name)
		}
		groupCondition := condition{children: make([]condition, 0, len(*group)), any: cfg.Any != nil}
		for i, child := range *group {
			compiled, err := compileCondition(child, resolve)
			if err != nil {
				return condition{}, fmt.Errorf("%s[%d]: %w", name, i, err)
			}
			groupCondition.children = append(groupCondition.children, compiled)
		}
		return groupCondition, nil
	}
	if cfg.Datasource == "" || cfg.Field == "" {
		return condition{}, fmt.Errorf("a comparison requires datasource and field")
	}
	var operator comparisonOperator
	var operand json.RawMessage
	for _, comparison := range [...]struct {
		operator comparisonOperator
		operand  json.RawMessage
	}{
		{compareEqual, cfg.Equals},
		{compareAtMost, cfg.LTE},
		{compareAtLeast, cfg.GTE},
	} {
		if comparison.operand == nil {
			continue
		}
		if operator != "" {
			return condition{}, fmt.Errorf("a comparison requires exactly one of equals, lte, or gte")
		}
		operator, operand = comparison.operator, comparison.operand
	}
	if operator == "" {
		return condition{}, fmt.Errorf("a comparison requires exactly one of equals, lte, or gte")
	}

	var expected any
	if err := json.Unmarshal(operand, &expected); err != nil {
		return condition{}, fmt.Errorf("invalid %s value: %w", operator, err)
	}
	if operator != compareEqual {
		if _, ok := expected.(float64); !ok {
			return condition{}, fmt.Errorf("%s must be a finite number", operator)
		}
	} else if _, boolean := expected.(bool); !boolean {
		if _, enum := expected.(string); !enum {
			return condition{}, fmt.Errorf("equals must be a string or boolean")
		}
	}
	source, err := resolve(cfg.Datasource)
	if err != nil {
		return condition{}, err
	}
	if source.loaded {
		field, exists := source.fields[cfg.Field]
		if !exists {
			return condition{}, fmt.Errorf("datasource %q has no scheduling field %q", cfg.Datasource, cfg.Field)
		}
		switch {
		case field.Numeric:
			if operator == compareEqual {
				return condition{}, fmt.Errorf("numeric field %q on datasource %q requires lte or gte", cfg.Field, cfg.Datasource)
			}
		case operator != compareEqual:
			return condition{}, fmt.Errorf("%s requires a numeric field, but %q on datasource %q is not numeric", operator, cfg.Field, cfg.Datasource)
		case len(field.EnumValues) == 0:
			if _, ok := expected.(bool); !ok {
				return condition{}, fmt.Errorf("datasource %q field %q requires a boolean", cfg.Datasource, cfg.Field)
			}
		default:
			if value, ok := expected.(string); !ok || !slices.Contains(field.EnumValues, value) {
				return condition{}, fmt.Errorf("datasource %q field %q requires one of %v", cfg.Datasource, cfg.Field, field.EnumValues)
			}
		}
	}
	return condition{source: source.index, datasource: cfg.Datasource, field: cfg.Field, expected: expected, operator: operator}, nil
}

type conditionMismatch struct {
	datasource string
	field      string
	reason     string
}

type datasourceFacts struct {
	current  map[string]types.SchedulingFact
	previous map[string]types.SchedulingFact
}

func (c condition) mismatch(now time.Time, facts []datasourceFacts) conditionMismatch {
	if c.children != nil {
		var failure conditionMismatch
		for _, child := range c.children {
			mismatch := child.mismatch(now, facts)
			if c.any && mismatch.reason == "" {
				return conditionMismatch{}
			}
			if !c.any && mismatch.reason != "" {
				return mismatch
			}
			if failure.reason == "" || mismatch.reason == "fact expired" {
				failure = mismatch
			}
		}
		return failure
	}
	failure := conditionMismatch{datasource: c.datasource, field: c.field}
	if c.source < 0 {
		failure.reason = "datasource unavailable"
		return failure
	}
	snapshot := facts[c.source]
	if fact, ok := snapshot.current[c.field]; ok {
		switch {
		case !fact.ValidUntil.After(now):
			failure.reason = "fact expired"
		case !c.matchesValue(fact.Value):
			failure.reason = "fact changed"
		}
	} else if previous, ok := snapshot.previous[c.field]; ok && !previous.ValidUntil.After(now) {
		failure.reason = "fact expired"
	} else {
		failure.reason = "fact unavailable"
	}
	return failure
}

func (c condition) matchesValue(value any) bool {
	if c.operator == compareEqual {
		return value == c.expected
	}
	number, ok := value.(float64)
	if !ok || math.IsNaN(number) || math.IsInf(number, 0) {
		return false
	}
	threshold := c.expected.(float64)
	if c.operator == compareAtMost {
		return number <= threshold
	}
	return number >= threshold
}
