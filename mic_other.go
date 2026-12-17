//go:build !darwin || ios

package mic

func open(Config) (*Stream, error) { return nil, ErrUnsupported }
