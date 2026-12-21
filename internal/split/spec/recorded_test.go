package spec_test

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/spec"
)

func replay(t *testing.T, recording string) spec.Verdict {
	t.Helper()
	at := filepath.Join("testdata", "junit", recording)
	data, err := os.ReadFile(filepath.Join(at, "plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := spec.ParsePlan(data)
	if err != nil {
		t.Fatal(err)
	}
	id := spec.PlanID(data)
	in := inputs(t, p, id)
	o := parse(t, p.Splitter, p.Options)
	for i, s := range p.Shards {
		got, err := o.Collect(t.TempDir(), filepath.Join(at, strconv.Itoa(i)), t.TempDir(), s.Specs, p.Listed())
		if err != nil {
			t.Fatal(err)
		}
		in[i] = with(t, in[i], got)
	}
	return p.Check(id, in)
}

func sorted(lines ...[]string) []string { return slices.Sorted(slices.Values(slices.Concat(lines...))) }

func TestReportsOfRealRunnersAreReadAsTheyRan(t *testing.T) {
	gradle := []string{"shop.CartTest › Inner › adds()=pass", "shop.CartTest › adds()=pass", "shop.CartTestExtra › adds()=pass",
		`shop.LoginTest › [1] "ann"=pass`, `shop.LoginTest › [2] "bob"=pass`, "shop.LoginTest › signsOut()=skip"}
	maven := []string{"shop.CartTest › Inner › adds=pass", "shop.CartTest › adds=pass", "shop.CartTestExtra › adds=pass",
		"shop.LoginTest › signsIn(String)[1]=pass", "shop.LoginTest › signsIn(String)[2]=pass", "shop.LoginTest › signsOut=skip"}
	dotnet := []string{"Api.PingTest › Answers=pass", "Shop.CartTest › Adds=pass", "Shop.CartTest+Inner › Adds=pass", "Shop.CartTestExtra › Adds=pass",
		`Shop.LoginTest › SignsIn(name: "ann.lee")=pass`, `Shop.LoginTest › SignsIn(name: "bob")=pass`, "Shop.LoginTest › SignsOut=skip"}
	nextest := []string{"shop › tests::adds=pass", "shop › tests::inner::adds=pass", "shop::cart › adds=pass", "shop::cart_extra › adds=pass",
		"shop::flaky › passes_on_retry=pass"}
	wdio := "test/cart.js › chrome.158_0_8127_88.linux.Cart"
	for name, c := range map[string]struct {
		tests      []string
		incomplete []string
		failed     []string
		flaky      []string
	}{
		"gradle-failing": {tests: sorted(gradle, []string{"shop.PriceTest › breaks()=fail"}),
			failed: []string{"shop.PriceTest › breaks(): org.opentest4j.AssertionFailedError: expected: <null> but was: <1>"}},
		"gradle-loose": {tests: sorted(gradle, []string{"shop.CartTestExtra › adds()=pass", "shop.PriceTest › breaks()=pass"}),
			incomplete: []string{"shard 0: ran shop.CartTestExtra, which it was not given", "incomplete split: doubled shop.CartTestExtra"}},
		"maven-failing": {tests: sorted(maven, []string{"shop.PriceTest › breaks=fail"}),
			failed: []string{"shop.PriceTest › breaks: org.opentest4j.AssertionFailedError: expected: <null> but was: <1>"}},
		"maven-loose": {tests: sorted(maven, []string{"shop.CartTestExtra › adds=pass", "shop.PriceTest › breaks=pass"}),
			incomplete: []string{"shard 0: ran shop.CartTestExtra, which it was not given", "incomplete split: doubled shop.CartTestExtra"}},
		"dotnet-failing": {tests: sorted(dotnet, []string{"Shop.PriceTest › Breaks=fail"}), failed: []string{"Shop.PriceTest › Breaks: Assert.Null() Failure: Value is not null"}},
		"dotnet-loose": {tests: sorted(dotnet, []string{"Shop.CartTest+Inner › Adds=pass", "Shop.CartTestExtra › Adds=pass", "Shop.PriceTest › Breaks=pass"}),
			incomplete: []string{"shard 1: ran Shop.CartTest+Inner, Shop.CartTestExtra, which it was not given", "incomplete split: doubled Shop.CartTest+Inner, Shop.CartTestExtra"}},
		"nextest-failing": {tests: sorted(nextest, []string{"shop::price › breaks=fail"}), failed: []string{"shop::price › breaks: thread 'breaks' (7348) panicked at tests/price.rs:3:5:"}},
		"nextest-flaky":   {tests: sorted(nextest, []string{"shop::price › breaks=pass"}), flaky: []string{"shop::flaky › passes_on_retry"}},
		"nextest-loose": {tests: sorted(nextest, nextest[2:], nextest[3:4], []string{"shop::price › breaks=pass", "shop::price › breaks=pass"}),
			incomplete: []string{"shard 0: ran shop::cart, shop::cart_extra, shop::flaky, shop::price, which it was not given", "shard 1: ran shop::cart_extra, which it was not given",
				"incomplete split: doubled shop::cart, shop::cart_extra, shop::flaky, shop::price"}},
		"pytest-failing": {tests: []string{"tests/test_cart.py › TestCart › test_breaks=fail", "tests/test_cart.py › TestCart.TestNested › test_total=pass", "tests/test_cart.py › test_param[1]=pass",
			"tests/test_cart.py › test_param[2]=pass", "tests/test_cart.py › test_skipped=skip", "tests/test_cart_extra.py › test_adds=pass", "tests/unit/test_login.py › test_adds=pass"},
			failed: []string{"tests/test_cart.py › TestCart › test_breaks: AssertionError: assert '1' is None"}},
		"rspec-failing": {tests: []string{"spec/cart_spec.rb › Cart adds=pass", "spec/cart_spec.rb › Cart breaks=fail", "spec/cart_spec.rb › Cart later=skip", "spec/cart_spec.rb › Cart nested adds=pass",
			"spec/unit/login_spec.rb › Login behaves like counts counts=pass", "spec/unit/login_spec.rb › Login counts=pass"}, failed: []string{"spec/cart_spec.rb › Cart breaks: expected: nil"}},
		"wdio-failing": {tests: []string{wdio + " › adds=pass", wdio + " › breaks #2=fail", wdio + " › breaks=skip", wdio + " › later=skip", wdio + ".nested › adds=pass",
			"test/login.js › chrome.158_0_8127_88.linux.Login › retries #2=pass", "test/login.js › chrome.158_0_8127_88.linux.Login › retries=skip"},
			failed: []string{wdio + " › breaks #2: '1' == undefined"}},
	} {
		t.Run(name, func(t *testing.T) {
			v := replay(t, name)
			if got := sorted(names(spec.Results{Specs: v.Specs})); !slices.Equal(got, c.tests) {
				t.Errorf("got the tests\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.tests, "\n"))
			}
			if !slices.EqualFunc(v.Incomplete, c.incomplete, func(got, want string) bool { return strings.HasPrefix(got, want+" (fix: ") }) {
				t.Errorf("got %q, want %q with a fix each", v.Incomplete, c.incomplete)
			}
			if failed, flaky := v.Lines(); !slices.Equal(failed, c.failed) || !slices.Equal(flaky, c.flaky) {
				t.Errorf("got failed %q and flaky %q", failed, flaky)
			}
		})
	}
}
