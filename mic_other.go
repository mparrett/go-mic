//go:build (!darwin || ios) && !js

package mic

func open(Config) (*Stream, error) { return nil, ErrUnsupported }
