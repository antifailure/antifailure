//go:build !linux || !(amd64 || arm64)

package confine

func become(Spec) error { return ErrUnsupported }
