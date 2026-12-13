package gocache

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Call is one go test command line as cmd/go's testFlags reads it: the arguments every test binary gets, the build
// flags that change what go list lists, and the package arguments.
type Call struct {
	TestArgs []string
	Build    []string
	Packages []string
}

type flagKind int

const (
	boolFlag flagKind = iota
	stringFlag
	intFlag
	durationFlag
)

var testFlags = map[string]flagKind{
	"run": stringFlag, "skip": stringFlag, "cpu": stringFlag, "short": boolFlag, "failfast": boolFlag, "fullpath": boolFlag,
	"parallel": intFlag, "timeout": durationFlag,
}

var buildFlags = map[string]flagKind{
	"race": boolFlag, "trimpath": boolFlag, "tags": stringFlag, "mod": stringFlag, "gcflags": stringFlag, "ldflags": stringFlag,
	"asmflags": stringFlag, "vet": stringFlag, "p": intFlag,
}

var listFlags = map[string]bool{"race": true, "tags": true, "mod": true}

// GraphFlag is the go flag that writes the action graph of a call, with the action ID of each test binary's link.
const GraphFlag = "debug-actiongraph"

// ParseCall reads the words after "go test" and the fields of the effective GOFLAGS as cmd/go's testFlags does, for the
// flags whose rendering it mirrors exactly; any other flag, a flag after the packages or a test flag in GOFLAGS is an error.
func ParseCall(words, goflags []string) (Call, error) {
	for _, f := range goflags {
		name, _, _ := strings.Cut(strings.TrimLeft(f, "-"), "=")
		name = strings.TrimPrefix(name, "test.")
		if _, build := buildFlags[name]; !build {
			return Call{}, fmt.Errorf("GOFLAGS sets -%s", name)
		}
	}
	var out Call
	var explicit []string
	json, timeoutSet := false, false
	for i := 0; i < len(words); i++ {
		w := words[i]
		if !strings.HasPrefix(w, "-") || w == "-" {
			out.Packages = append(out.Packages, w)
			continue
		}
		if len(out.Packages) > 0 {
			return Call{}, fmt.Errorf("the flag %s follows the packages", w)
		}
		name, value, hasValue := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(w, "-"), "-"), "=")
		short := strings.TrimPrefix(name, "test.")
		kind, isTest := testFlags[short]
		buildKind, isBuild := buildFlags[name]
		switch {
		case name == "json":
			v, err := boolValue(value, hasValue)
			if err != nil {
				return Call{}, err
			}
			json = v
			continue
		case name == GraphFlag:
			if !hasValue {
				i++
			}
			continue
		case isTest:
		case isBuild:
			kind = buildKind
		default:
			return Call{}, fmt.Errorf("the flag %s is not mirrored", w)
		}
		if kind != boolFlag && !hasValue {
			if i+1 >= len(words) {
				return Call{}, fmt.Errorf("the flag %s has no value", w)
			}
			i++
			value, hasValue = words[i], true
		}
		rendered, err := render(kind, value, hasValue)
		if err != nil {
			return Call{}, fmt.Errorf("the flag %s: %w", w, err)
		}
		if isBuild {
			if listFlags[name] {
				out.Build = append(out.Build, "-"+name+"="+rendered)
			}
			continue
		}
		if short == "timeout" {
			timeoutSet = true
		}
		explicit = append(explicit, "-test."+short+"="+rendered)
	}
	var injected []string
	if json {
		injected = append(injected, "-test.v=test2json")
	}
	if !timeoutSet {
		injected = append(injected, "-test.timeout="+(10*time.Minute).String())
	}
	out.TestArgs = append(injected, explicit...)
	return out, nil
}

func boolValue(value string, hasValue bool) (bool, error) {
	if !hasValue {
		return true, nil
	}
	return strconv.ParseBool(value)
}

func render(kind flagKind, value string, hasValue bool) (string, error) {
	switch kind {
	case boolFlag:
		v, err := boolValue(value, hasValue)
		return strconv.FormatBool(v), err
	case intFlag:
		v, err := strconv.ParseInt(value, 0, strconv.IntSize)
		return strconv.FormatInt(v, 10), err
	case durationFlag:
		v, err := time.ParseDuration(value)
		return v.String(), err
	}
	return value, nil
}

// CacheArgs keeps the test binary arguments go test's cache keys on, as tryCacheWithID does; ok is false when one
// makes the run uncacheable.
func CacheArgs(args []string) ([]string, bool) {
	var out []string
	for _, arg := range args {
		name, _, found := strings.Cut(arg, "=")
		if !found || !strings.HasPrefix(arg, "-test.") {
			return nil, false
		}
		switch name {
		case "-test.benchtime", "-test.cpu", "-test.list", "-test.parallel", "-test.run", "-test.short", "-test.skip",
			"-test.timeout", "-test.failfast", "-test.v", "-test.fullpath":
			out = append(out, arg)
		case "-test.coverprofile", "-test.outputdir":
		default:
			return nil, false
		}
	}
	return out, true
}
