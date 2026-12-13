package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/exec/local"
	splitgotest "github.com/versatile-sh/vtc/internal/split/gotest"
	gotestsplit "github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/internal/vxengine"
)

func inlineGoTest(exe string) local.Inliner {
	return func(ctx context.Context, call local.Call) (int, bool) {
		command, redirected := strings.CutSuffix(call.Command, gotestsplit.ResultsRedirect)
		words, ok := splitgotest.Words(command)
		if !ok || len(words) < 4 || words[0] != exe || words[1] != "go-test" || words[2] != gotestsplit.EngineWord || words[3] == gotestsplit.ReuseWord {
			return 0, false
		}
		if !vxengine.InProcessAllowed(call.Env) || vxengine.Find(call.Env) != "" || (redirected && call.Results == "") {
			return 0, false
		}
		var stdout io.Writer = call.Log
		if redirected {
			f, err := os.Create(call.Results)
			if err != nil {
				fmt.Fprintf(call.Log, "shinsoku: %v\n", err)
				return 1, true
			}
			defer f.Close()
			stdout = f
		}
		return goTestCmd(ctx, Env{Now: time.Now, Dir: call.Dir, Environ: call.Env, Groups: call.Group}, words[2:], stdout, call.Log), true
	}
}
