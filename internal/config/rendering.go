package config

import (
	"fmt"
	"github.com/benwiebe/udb-plugin-library/types"
)

// RenderingConfig controls Core's board rendering policy.
type RenderingConfig struct {
	Scaling types.ScalingPolicy `json:"scaling,omitempty"`
}

func (c *RootConfig) ScalingPolicy() types.ScalingPolicy {
	if c.Rendering == nil || c.Rendering.Scaling == "" {
		return types.ScalingBoth
	}
	return c.Rendering.Scaling
}

func (c *RootConfig) ValidateRendering() error {
	switch c.ScalingPolicy() {
	case types.ScalingNone, types.ScalingUp, types.ScalingDown, types.ScalingBoth:
		return nil
	default:
		return fmt.Errorf("rendering.scaling must be none, up, down, or both")
	}
}
