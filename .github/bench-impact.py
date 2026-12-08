import os, subprocess, sys, time, resource, statistics, shutil, json

root = os.getcwd()
shk = os.path.join(root, "shk")
fx = os.path.join(os.environ["RUNNER_TEMP"], "fixture")
env = dict(os.environ, GOFLAGS="", GOWORK="off", GIT_CONFIG_GLOBAL="/dev/null", GIT_CONFIG_NOSYSTEM="1")


def sh(*a, cwd=fx, check=True):
    return subprocess.run(a, cwd=cwd, env=env, check=check, capture_output=True, text=True)


def timed(*a):
    t = time.time()
    r0 = resource.getrusage(resource.RUSAGE_CHILDREN)
    p = subprocess.run(a, cwd=fx, env=env, capture_output=True, text=True)
    r1 = resource.getrusage(resource.RUSAGE_CHILDREN)
    return p, time.time() - t, (r1.ru_utime + r1.ru_stime) - (r0.ru_utime + r0.ru_stime), r1.ru_maxrss / 1024


def rewrite(path, a, b):
    text = open(path).read()
    open(path, "w").write(text.replace(a, b))


subprocess.run(["go", "build", "-o", shk, "./cmd/shinsoku"], check=True)
shutil.rmtree(fx, ignore_errors=True)
os.makedirs(os.path.join(fx, "core"))
open(os.path.join(fx, "go.mod"), "w").write("module example.com/fx\n\ngo 1.21\n")
open(os.path.join(fx, ".gitignore"), "w").write(".shinsoku/\n")
open(os.path.join(fx, "shinsoku.yml"), "w").write(
    "version: 1\ngates:\n  check:\n    trust: {agreements: 1}\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n"
    "        select: gotest\n        split: {by: gotest, target: 1s, flags: \"-count=1\"}\n")
open(os.path.join(fx, "core", "core.go"), "w").write(
    "package core\n\nfunc F(x int) int { return x + 1 }\n\nfunc Spin(n int) int {\n\ts := 0\n\tfor i := 0; i < n; i++ {\n\t\ts += i % 7\n\t}\n\treturn s\n}\n")
tests = "package core\n\nimport \"testing\"\n\nfunc TestF1(t *testing.T) {\n\tif F(1) != 2 {\n\t\tt.Fatal(F(1))\n\t}\n}\n\nfunc TestF2(t *testing.T) {\n\tif F(2) != 3 {\n\t\tt.Fatal(F(2))\n\t}\n}\n"
for i in range(38):
    tests += "\nfunc TestSpin%02d(t *testing.T) {\n\tif Spin(150000000) < 0 {\n\t\tt.Fatal(\"x\")\n\t}\n}\n" % i
open(os.path.join(fx, "core", "core_test.go"), "w").write(tests)
sh("git", "init", "-q", "-b", "main")
sh("git", "-c", "user.email=b@b", "-c", "user.name=b", "add", "-A")
sh("git", "-c", "user.email=b@b", "-c", "user.name=b", "commit", "-qm", "init")

mp = os.path.join(fx, ".shinsoku", "impact", "check-test.json")


def wait_map():
    for _ in range(600):
        if os.path.exists(mp) and not os.path.exists(mp + ".lock"):
            return
        time.sleep(2)
    sys.exit("map was not learned")


p, *_ = timed(shk, "run")
print(p.stdout, p.stderr)
wait_map()
sh("git", "switch", "-q", "-c", "leaf")
src = os.path.join(fx, "core", "core.go")
body = "func F(x int) int { return x + 1 }"
edit = "func F(x int) int { return 1 + x }"
rewrite(src, body, edit)
sh("git", "-c", "user.email=b@b", "-c", "user.name=b", "commit", "-qam", "leaf")
p, *_ = timed(shk, "shadow", "--since", "main")
print(p.stdout, p.stderr)
sh("git", "switch", "-q", "main")
sh("git", "branch", "-qD", "leaf")
shutil.rmtree(os.path.join(fx, ".shinsoku", "passed"), ignore_errors=True)
shutil.rmtree(os.path.join(fx, ".shinsoku", "impact"), ignore_errors=True)
timed(shk, "run")
wait_map()
hold = os.path.join(fx, "hold")
shutil.rmtree(hold, ignore_errors=True)
os.makedirs(hold)
shutil.copytree(os.path.join(fx, ".shinsoku", "passed"), os.path.join(hold, "passed"))
shutil.copytree(os.path.join(fx, ".shinsoku", "impact"), os.path.join(hold, "impact"))

res = {"impact": [], "pkg": []}
logs = {}
for i in range(5):
    for mode in ("impact", "pkg"):
        sh("git", "checkout", "-q", "core/core.go")
        for d in ("passed", "impact"):
            shutil.rmtree(os.path.join(fx, ".shinsoku", d), ignore_errors=True)
            shutil.copytree(os.path.join(hold, d), os.path.join(fx, ".shinsoku", d))
        if mode == "pkg":
            os.remove(mp)
        rewrite(src, body, edit)
        p, wall, cpu, rss = timed(shk, "run")
        if p.returncode != 0:
            sys.exit("run failed: " + p.stdout + p.stderr)
        res[mode].append((wall, cpu, rss))
        logs[mode] = p.stdout + p.stderr
        print(mode, i, "%.2f %.2f %.0f" % (wall, cpu, rss))
        sh("git", "checkout", "-q", "core/core.go")

for m in logs:
    print("---", m)
    print(logs[m])
med = {m: [statistics.median(c) for c in zip(*res[m])] for m in res}
table = "| | package-level only | test-level impact |\n|---|---|---|\n"
table += "| Relógio | %.2f s | %.2f s |\n| CPU | %.2f s | %.2f s |\n| RAM | %.0f MB | %.0f MB |\n" % (
    med["pkg"][0], med["impact"][0], med["pkg"][1], med["impact"][1], med["pkg"][2], med["impact"][2])
print(table)
open(os.environ.get("GITHUB_STEP_SUMMARY", os.devnull), "a").write(table)
