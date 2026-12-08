package app_test

import "runtime"

func otherArch() string {
	if runtime.GOARCH == "arm64" {
		return "amd64"
	}
	return "arm64"
}

func archLevelEnv() string {
	if runtime.GOARCH == "arm64" {
		return "GOARM64=v8.1"
	}
	return "GOAMD64=v3"
}
