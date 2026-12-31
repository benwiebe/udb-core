package plugins

import (
	"maps"
	"slices"

	"github.com/benwiebe/udb-core/internal/config"
	library "github.com/benwiebe/udb-plugin-library"
)

func (r *BoardRuntime) Catalog(startup BoardSnapshot) config.BoardCatalog {
	catalog := config.BoardCatalog{
		BoardTypes:  []config.BoardTypeOption{},
		AlertTypes:  []config.AlertTypeOption{},
		Datasources: r.DatasourceOptions(),
	}
	type factoryKey struct{ plugin, board string }
	names := make(map[factoryKey]string)
	for _, board := range startup.regular {
		if board.Name != "" {
			names[factoryKey{board.Config.Plugin, board.Config.BoardId}] = board.Name
		}
	}
	events := make(map[factoryKey]string)
	for _, board := range startup.alerts {
		if board.EventType != "" {
			key := factoryKey{board.Config.Plugin, board.Config.BoardID}
			if previous, known := events[key]; known && previous != board.EventType {
				events[key] = ""
			} else {
				events[key] = board.EventType
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(r.plugins.ById)) {
		plugin := r.plugins.ById[id]
		if provider, ok := plugin.(library.UdbBoardPlugin); ok {
			factories := provider.GetBoardMap()
			for _, boardID := range slices.Sorted(maps.Keys(factories)) {
				factory := factories[boardID]
				if factory == nil {
					continue
				}
				if board := factory(); !nilInstance(board) && hasBoardRenderer(board) {
					catalog.BoardTypes = append(catalog.BoardTypes, config.BoardTypeOption{
						Plugin: id, BoardID: boardID, Name: names[factoryKey{id, boardID}], DatasourceType: board.GetDatasourceType(),
					})
				}
			}
		}
		if provider, ok := plugin.(library.UdbAlertBoardPlugin); ok {
			factories := provider.GetAlertBoardMap()
			for _, boardID := range slices.Sorted(maps.Keys(factories)) {
				factory := factories[boardID]
				if factory == nil {
					continue
				}
				catalog.AlertTypes = append(catalog.AlertTypes, config.AlertTypeOption{
					Plugin: id, BoardID: boardID, EventType: events[factoryKey{id, boardID}],
				})
			}
		}
	}

	return catalog
}

func (r *BoardRuntime) DatasourceOptions() []config.BoardDatasourceOption {
	options := make([]config.BoardDatasourceOption, 0, len(r.sources))
	for _, id := range slices.Sorted(maps.Keys(r.sources)) {
		descriptor := r.catalog[id]
		option := config.BoardDatasourceOption{ID: id, Type: descriptor.Type, AlertTypes: r.alerts[id]}
		if descriptor.SupportsScheduling {
			fields := descriptor.SchedulingFields
			option.Fields = make(map[string]config.BoardConditionField, len(fields))
			for name, field := range fields {
				option.Fields[name] = config.BoardConditionField{
					Description: field.Description, Numeric: field.Numeric,
					EnumValues: slices.Clone(field.EnumValues), Unit: field.Unit,
				}
			}
		}
		options = append(options, option)
	}
	return options
}
