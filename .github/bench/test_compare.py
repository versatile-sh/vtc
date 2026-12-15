import json
import os
import tempfile
import unittest

import compare
import compare_grid


def stream(*events):
    return [json.dumps(e) for e in events]


def write(d, name, lines):
    p = os.path.join(d, name)
    with open(p, "w") as f:
        f.write("\n".join(lines) + "\n")
    return p


def ev(action, pkg, test=None, out=""):
    e = {"Action": action, "Package": pkg}
    if test:
        e["Test"] = test
    if out:
        e["Output"] = out
    return e


class ParseJSONLines(unittest.TestCase):
    def test_pass_fail_and_top_level_tests_only(self):
        lines = stream(
            ev("pass", "p/a", "TestA"),
            ev("fail", "p/a", "TestB"),
            ev("pass", "p/a", "TestB/sub"),
            ev("skip", "p/a", "TestC"),
            ev("fail", "p/a"),
            ev("pass", "p/b"),
        )
        v, t, c, text = compare.parse_json_lines(lines)
        self.assertEqual(v, {"p/a": "fail", "p/b": "pass"})
        self.assertEqual(t, {("p/a", "TestA"): "pass", ("p/a", "TestB"): "fail", ("p/a", "TestC"): "skip"})
        self.assertEqual(c, set())
        self.assertFalse(text)

    def test_cached_package(self):
        lines = stream(ev("output", "p/a", out="ok  \tp/a\t(cached)\n"), ev("pass", "p/a"))
        _, _, c, _ = compare.parse_json_lines(lines)
        self.assertEqual(c, {"p/a"})

    def test_text_mode_lines(self):
        v, t, c, text = compare.parse_json_lines(["ok  \tp/a\t0.1s\n", "FAIL\tp/b\t0.2s\n", "?   \tp/c\t[no test files]\n", "ok  \tp/d\t(cached)\n"])
        self.assertEqual(v, {"p/a": "pass", "p/b": "fail", "p/d": "pass"})
        self.assertEqual(c, {"p/d"})
        self.assertTrue(text)


class Load(unittest.TestCase):
    def test_a_failure_in_any_shard_wins_over_a_later_pass(self):
        with tempfile.TemporaryDirectory() as d:
            first = write(d, "s0.json", stream(ev("fail", "p/a", "TestX"), ev("fail", "p/a")))
            second = write(d, "s1.json", stream(ev("pass", "p/a", "TestX"), ev("pass", "p/a")))
            for order in ([first, second], [second, first]):
                v, t, _ = compare.load(order)
                self.assertEqual(v, {"p/a": "fail"})
                self.assertEqual(t, {("p/a", "TestX"): "fail"})

    def test_a_missing_file_is_skipped(self):
        v, t, c = compare.load(["/nonexistent/test.json"])
        self.assertEqual((v, t, c), ({}, {}, set()))


def row(tool, rep, verdict, tests, rc=0, wall=1.0):
    return {"tool": tool, "rep": rep, "verdict": verdict, "tests_map": tests, "rc": rc, "wall": wall, "runner": wall, "cached": 0, "pkgs": len(verdict), "tests": len(tests)}


class Combine(unittest.TestCase):
    def doc(self, sj, rows):
        return {"shard_job": sj, "repo": "r", "case": "cold", "sha": "0" * 40, "n": 1, "shards": 2, "picked": {}, "nx_projects": [], "nx_project_used": None, "rows": rows}

    def run_combine(self, docs):
        with tempfile.TemporaryDirectory() as d:
            files = []
            for i, doc in enumerate(docs):
                p = os.path.join(d, f"{i}.json")
                with open(p, "w") as f:
                    json.dump(doc, f)
                files.append(p)
            return compare_grid.combine(files)

    def test_a_package_cut_across_shards_fails_when_any_shard_failed(self):
        ref = row("gotest", 0, {"p/a": "fail"}, {"p/a TestX": "fail", "p/a TestY": "pass"}, rc=1)
        ref["parity"] = "ref"
        s0 = row("vtc", 0, {"p/a": "fail"}, {"p/a TestX": "fail"}, rc=1)
        s1 = row("vtc", 0, {"p/a": "pass"}, {"p/a TestY": "pass"})
        for docs in ([self.doc(0, [ref, s0]), self.doc(1, [dict(ref), s1])], [self.doc(0, [ref, s1]), self.doc(1, [dict(ref), s0])]):
            out = self.run_combine(docs)
            cell = next(r for r in out["rows"] if r["tool"] == "vtc")
            self.assertEqual(cell["parity"], "same")
            self.assertEqual(cell["pkgs"], 1)

    def test_a_missing_shard_is_incomplete(self):
        ref = row("gotest", 0, {"p/a": "pass"}, {})
        s0 = row("vtc", 0, {"p/a": "pass"}, {})
        out = self.run_combine([self.doc(0, [ref, s0]), self.doc(1, [dict(ref)])])
        self.assertEqual(next(r for r in out["rows"] if r["tool"] == "vtc")["parity"], "incomplete")


class Judge(unittest.TestCase):
    def test_same_diff_subset_and_exit_code(self):
        rows = [
            row("gotest", 0, {"a": "pass", "b": "fail"}, {"a T": "pass"}, rc=1),
            row("vtc", 0, {"a": "pass", "b": "fail"}, {"a T": "pass"}, rc=1),
            row("vxtest", 0, {"a": "pass", "b": "pass"}, {"a T": "pass"}, rc=1),
            row("vtc-aff", 0, {"b": "fail"}, {}, rc=1),
            row("gonaive", 0, {"a": "pass", "b": "fail"}, {"a T": "pass"}, rc=0),
        ]
        compare.judge(rows, -1)
        got = {r["tool"]: r["parity"] for r in rows}
        self.assertEqual(got, {"gotest": "ref", "vtc": "same", "vxtest": "DIFF", "vtc-aff": "subset", "gonaive": "DIFF"})
        self.assertNotIn("verdict", rows[0])

    def test_sharded_rows_wait_for_the_grid(self):
        rows = [row("gotest", 0, {"a": "pass"}, {}), row("vtc", 0, {"a": "pass"}, {}), row("vxtest", 0, {"a": "pass"}, {})]
        compare.judge(rows, 1)
        self.assertEqual([r["parity"] for r in rows], ["pending", "pending", "same"])
        self.assertIn("verdict", rows[0])


if __name__ == "__main__":
    unittest.main()
