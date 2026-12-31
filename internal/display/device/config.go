package device

// Config contains only display settings that can be sent to a driver host.
type Config struct {
	Type                   string `json:"type,omitempty"`
	Height                 int    `json:"height"`
	Width                  int    `json:"width"`
	Brightness             int    `json:"brightness,omitempty"`
	GpioMapping            string `json:"gpio_mapping,omitempty"`
	Scale                  int    `json:"scale,omitempty"`
	Listen                 string `json:"listen,omitempty"`
	DisableHardwarePulsing bool   `json:"disable_hardware_pulsing,omitempty"`
}
