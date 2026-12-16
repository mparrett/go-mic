//go:build !darwin

package mic

func open(Config) (*Stream, error) { return nil, ErrUnsupported }
