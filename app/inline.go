package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/exec/local"
	"github.com/versatile-sh/vtc/internal/split/ci"
	splitgotest "github.com/versatile-sh/vtc/internal/split/gotest"
	gotestsplit "github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/internal/vxengine"
)

func engineGoTest(exe string) local.Faster {
	return func(command, state string, env []string) string {
		engine := ci.Quote(exe) + " go-test " + gotestsplit.EngineWord
		told := engine
		if state != "" {
			told += " " + ci.Quote(gotestsplit.StateWord+state)
		}
		if exe != "" && strings.Contains(command, engine+" ") {
			return strings.ReplaceAll(command, engine+" ", told+" ")
		}
		words, ok := splitgotest.Words(command)
		if !ok || exe == "" || len(words) < 3 || words[0] != "go" || words[1] != "test" || !vxengine.Selected(env) || !vxengine.Takes(words[2:], env) {
			return command
		}
		quoted := []string{told}
		for _, w := range words[2:] {
			quoted = append(quoted, ci.Quote(w))
		}
		return strings.Join(quoted, " ")
	}
}

func inlineGoTest(exe string) local.Inliner {
	return func(ctx context.Context, call local.Call) (int, bool) {
		command, redirected := strings.CutSuffix(call.Command, gotestsplit.ResultsRedirect)
		words, ok := splitgotest.Words(command)
		if !ok || len(words) < 4 || words[0] != exe || words[1] != "go-test" || words[2] != gotestsplit.EngineWord {
			return 0, false
		}
		if o, _ := engineWords(words[3:]); o.reuse {
			return 0, false
		}
		if !vxengine.InProcessAllowed(call.Env) || vxengine.Find(call.Env) != "" || (redirected && call.Results == "") {
			return 0, false
		}
		var stdout io.Writer = call.Log
		if redirected {
			f, err := os.Create(call.Results)
			if err != nil {
				fmt.Fprintf(call.Log, "vtc: %v\n", err)
				return 1, true
			}
			defer f.Close()
			stdout = f
		}
		return goTestCmd(ctx, Env{Now: time.Now, Dir: call.Dir, Environ: call.Env, Groups: call.Group}, words[2:], stdout, call.Log), true
	}
}
