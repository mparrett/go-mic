//go:build (!darwin || ios) && !js && !(linux && !android && (amd64 || arm64 || 386 || arm || loong64 || ppc64le || riscv64 || s390x))

package mic

func open(Config) (*Stream, error) { return nil, ErrUnsupported }
