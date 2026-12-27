//go:build !seccomp

package security

const useSeccomp = false

func installSeccomp() int { return 0 }
