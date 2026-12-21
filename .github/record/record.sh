set -u
here=$(cd "$(dirname "$0")" && pwd)
out=$RUNNER_TEMP/record
work=$RUNNER_TEMP/work
vtc=$RUNNER_TEMP/bin/vtc
mkdir -p "$out" "$work" "$RUNNER_TEMP/shim"
wrong=0

cat > "$RUNNER_TEMP/shim/rm" <<'SH'
#!/bin/sh
for last; do :; done
case ${last##*/} in
tmp.*) [ -n "${KEEP-}" ] && mkdir -p "$KEEP" && cp -r "$last/." "$KEEP" ;;
esac
exec /bin/rm "$@"
SH
chmod +x "$RUNNER_TEMP/shim/rm"
export PATH=$RUNNER_TEMP/shim:$PATH

prove() {
  local d=$out/$1 task=$2 shards=$3 want=$4 got i
  mkdir -p "$d"
  /bin/rm -rf .vtc/spec
  "$vtc" spec plan "$task" --shards "$shards" > "$d/plan.txt" 2>&1
  cp .vtc/spec-plan.json "$d/plan.json"
  for ((i = 0; i < shards; i++)); do
    KEEP=$d/raw-$i "$vtc" spec test --shard "$i" > "$d/shard-$i.txt" 2>&1
    cp -r ".vtc/spec/$i" "$d/record-$i"
  done
  "$vtc" spec check .vtc/spec-plan.json .vtc/spec/* --junit "$d/junit.xml" > "$d/check.txt" 2>&1
  got=$?
  echo "== $1: check exits $got, want $want"
  cat "$d/plan.txt" "$d/check.txt"
  if [ "$got" != "$want" ]; then wrong=1; tail -n 40 "$d"/shard-*.txt; fi
}

same() {
  local d=$out/$1 got
  mkdir -p "$d"
  sed -i "s/shards: 2/shards: $2/" vtc.yml
  printf '%s\n' .vtc/ .gradle/ build/ target/ bin/ obj/ v/ node_modules/ __pycache__/ .pytest_cache/ Cargo.lock > .gitignore
  git init -q . && git add -A && git -c user.name=record -c user.email=record@example.com commit -qm project
  {
    "$vtc" run --serial --label reference
    "$vtc" run
    "$vtc" compare
  } > "$d/compare.txt" 2>&1
  got=$?
  /bin/rm -rf .vtc
  echo "== $1: compare exits $got, want 0"
  tail -n 2 "$d/compare.txt"
  if [ "$got" != 0 ]; then wrong=1; cat "$d/compare.txt"; fi
}

project() { mkdir -p "$work/$1" && cd "$work/$1" || exit 1; }

also() {
  local more
  more=$(sed -n '/- id: strict/,$p' vtc.yml | sed "s/id: strict/id: $1/; $2")
  printf '%s\n' "$more" >> vtc.yml
}

project gradle
mkdir -p src/test/java/shop
echo "rootProject.name = 'shop'" > settings.gradle
cat > build.gradle <<'G'
plugins { id 'java' }
repositories { mavenCentral() }
dependencies {
  testImplementation 'org.junit.jupiter:junit-jupiter:6.1.3'
  testRuntimeOnly 'org.junit.platform:junit-platform-launcher'
}
test { useJUnitPlatform() }
G
cat > src/test/java/shop/CartTest.java <<'J'
package shop;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Nested;
import org.junit.jupiter.api.Test;

class CartTest {
  @Test void adds() { assertEquals(2, 1 + 1); }

  @Nested class Inner {
    @Test void adds() { assertEquals(42, 20 + 22); }
  }
}
J
cat > src/test/java/shop/CartTestExtra.java <<'J'
package shop;

import org.junit.jupiter.api.Test;

class CartTestExtra {
  @Test void adds() {}
}
J
cat > src/test/java/shop/LoginTest.java <<'J'
package shop;

import org.junit.jupiter.api.Disabled;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

class LoginTest {
  @ParameterizedTest @ValueSource(strings = {"ann", "bob"}) void signsIn(String name) {}

  @Test @Disabled("later") void signsOut() {}
}
J
cat > src/test/java/shop/PriceTest.java <<'J'
package shop;

import static org.junit.jupiter.api.Assertions.assertNull;

import org.junit.jupiter.api.Test;

class PriceTest {
  @Test void breaks() { assertNull(System.getenv("BREAK")); }
}
J
cat > vtc.yml <<'Y'
version: 1
gates:
  check:
    steps:
      - id: strict
        run: gradle test
        split:
          by: spec
          unit: name
          shards: 2
          list: find src/test/java -name '*Test*.java' | sed 's|^src/test/java/||; s|\.java$||; s|/|.|g'
          each: --tests {}
          command: rm -rf build/test-results/test; gradle test --rerun {specs}; s=$?; cp build/test-results/test/*.xml {results}; exit $s
Y
same gradle 1
also loose 's|each: .*|each: --tests {}*|'
prove gradle strict 2 0
prove gradle-loose loose 4 1
BREAK=1 prove gradle-failing strict 2 1

project maven
mkdir -p src/test
cp -r ../gradle/src/test/java src/test/
cat > pom.xml <<'X'
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>shop</groupId>
  <artifactId>shop</artifactId>
  <version>1</version>
  <properties>
    <maven.compiler.release>17</maven.compiler.release>
    <project.build.sourceEncoding>UTF-8</project.build.sourceEncoding>
  </properties>
  <dependencies>
    <dependency>
      <groupId>org.junit.jupiter</groupId>
      <artifactId>junit-jupiter</artifactId>
      <version>6.1.3</version>
      <scope>test</scope>
    </dependency>
  </dependencies>
  <build>
    <plugins>
      <plugin>
        <artifactId>maven-surefire-plugin</artifactId>
        <version>3.7.0</version>
      </plugin>
    </plugins>
  </build>
</project>
X
cat > vtc.yml <<'Y'
version: 1
gates:
  check:
    steps:
      - id: strict
        run: mvn -B test
        split:
          by: spec
          unit: name
          shards: 2
          list: find src/test/java -name '*Test*.java' | sed 's|^src/test/java/||; s|\.java$||; s|/|.|g'
          join: comma
          command: mvn -B clean test -Dtest={specs}; s=$?; cp target/surefire-reports/TEST-*.xml {results}; exit $s
Y
same maven 1
also loose 's|join: comma|each: "{}*"\n          join: comma|'
prove maven strict 2 0
prove maven-loose loose 4 1
BREAK=1 prove maven-failing strict 2 1

project dotnet
export DOTNET_CLI_TELEMETRY_OPTOUT=1 DOTNET_NOLOGO=1
echo '{"sdk":{"version":"10.0.100","rollForward":"latestFeature"}}' > global.json
mkdir -p Shop Api
printf '<Solution>\n  <Project Path="Shop/Shop.csproj" />\n  <Project Path="Api/Api.csproj" />\n</Solution>\n' > shop.slnx
cat > Shop/Shop.csproj <<'X'
<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <TargetFramework>net10.0</TargetFramework>
    <ImplicitUsings>enable</ImplicitUsings>
    <IsPackable>false</IsPackable>
  </PropertyGroup>
  <ItemGroup>
    <PackageReference Include="Microsoft.NET.Test.Sdk" Version="18.13.0" />
    <PackageReference Include="xunit" Version="2.9.3" />
    <PackageReference Include="xunit.runner.visualstudio" Version="3.1.5" />
    <PackageReference Include="JunitXml.TestLogger" Version="8.1.0" />
  </ItemGroup>
</Project>
X
cp Shop/Shop.csproj Api/Api.csproj
cat > Api/Tests.cs <<'C'
using Xunit;

namespace Api;

public class PingTest {
  [Fact] public void Answers() { }
}
C
cat > Shop/Tests.cs <<'C'
using Xunit;

namespace Shop;

public class CartTest {
  [Fact] public void Adds() => Assert.Equal(2, 1 + 1);

  public class Inner {
    [Fact] public void Adds() => Assert.Equal(42, 20 + 22);
  }
}

public class CartTestExtra {
  [Fact] public void Adds() { }
}

public class LoginTest {
  [Theory, InlineData("ann.lee"), InlineData("bob")] public void SignsIn(string name) => Assert.NotEmpty(name);

  [Fact(Skip = "later")] public void SignsOut() { }
}

public class PriceTest {
  [Fact] public void Breaks() => Assert.Null(Environment.GetEnvironmentVariable("BREAK"));
}
C
cat > vtc.yml <<'Y'
version: 1
gates:
  check:
    steps:
      - id: strict
        run: dotnet test
        split:
          by: spec
          unit: name
          shards: 2
          list: out=$(dotnet test --list-tests) && printf '%s\n' "$out" | sed -n 's/(.*//; s/^    \(.*\)\.[^.]*$/\1/p' | sort -u
          each: FullyQualifiedName~{}.
          join: "|"
          command: dotnet test --filter {specs} --logger "junit;LogFileName={assembly}.{framework}.xml" --results-directory {results}
Y
same dotnet 1
also loose 's|each: .*|each: FullyQualifiedName~{}|'
dotnet --version
prove dotnet strict 2 0
prove dotnet-loose loose 6 1
BREAK=1 prove dotnet-failing strict 2 1

project nextest
nextest=cargo-nextest-0.9.154-x86_64-unknown-linux-gnu.tar.gz
curl -fsSLo "$RUNNER_TEMP/$nextest" "https://github.com/nextest-rs/nextest/releases/download/cargo-nextest-0.9.154/$nextest"
echo "4168dffaa1d41dd9490c7027e4f59fe654d0a139cebcc96bf418d42c7c4b0e31  $RUNNER_TEMP/$nextest" | sha256sum -c - && tar xzf "$RUNNER_TEMP/$nextest" -C "$RUNNER_TEMP/bin"
export PATH=$RUNNER_TEMP/bin:$PATH
mkdir -p src tests .config
printf '[package]\nname = "shop"\nversion = "0.1.0"\nedition = "2021"\n' > Cargo.toml
printf '[profile.ci.junit]\npath = "junit.xml"\n' > .config/nextest.toml
cat > src/lib.rs <<'R'
pub fn add(a: u64, b: u64) -> u64 {
    a + b
}

#[cfg(test)]
mod tests {
    #[test]
    fn adds() {
        assert_eq!(crate::add(1, 1), 2);
    }

    #[test]
    #[ignore]
    fn later() {}

    mod inner {
        #[test]
        fn adds() {
            assert_eq!(crate::add(20, 22), 42);
        }
    }
}
R
cat > tests/cart.rs <<'R'
#[test]
fn adds() {
    assert_eq!(shop::add(1, 1), 2);
}
R
cp tests/cart.rs tests/cart_extra.rs
cat > tests/price.rs <<'R'
#[test]
fn breaks() {
    assert!(std::env::var("BREAK").is_err(), "BREAK is set");
}
R
cat > tests/flaky.rs <<'R'
#[test]
fn passes_on_retry() {
    let Ok(dir) = std::env::var("FLAKY") else { return };
    let mark = std::path::Path::new(&dir).join("mark");
    assert!(mark.exists() || std::fs::write(&mark, "").is_err(), "first attempt");
}
R
cat > vtc.yml <<'Y'
version: 1
gates:
  check:
    steps:
      - id: strict
        run: cargo nextest run
        split:
          by: spec
          unit: name
          shards: 2
          list: out=$(cargo nextest list --message-format json) && printf '%s' "$out" | jq -r '."rust-suites" | to_entries[] | select(.value.testcases != {}) | .key'
          each: binary_id(={})
          join: " | "
          command: rm -f target/nextest/ci/junit.xml; cargo nextest run --profile ci --no-fail-fast -E {specs}; s=$?; cp target/nextest/ci/junit.xml {results}; exit $s
Y
same nextest 1
strict=$(cat vtc.yml)
also loose 's|each: .*|each: binary_id(~{})|'
prove nextest strict 2 0
prove nextest-loose loose 5 1
BREAK=1 prove nextest-failing strict 2 1
printf '%s\n' "$strict" | sed 's|--no-fail-fast|--retries 1|' > vtc.yml
FLAKY=$(mktemp -d) prove nextest-flaky strict 2 0

project pytest
mkdir -p tests/unit
python3 -m venv v && v/bin/pip -q install pytest==9.0.2
export PATH=$work/pytest/v/bin:$PATH
cat > tests/test_cart.py <<'P'
import os
import pytest


class TestCart:
    class TestNested:
        def test_total(self):
            assert 1 + 1 == 2

    def test_breaks(self):
        broken = os.environ.get("BREAK")
        assert broken is None


@pytest.mark.parametrize("n", [1, 2])
def test_param(n):
    assert n


@pytest.mark.skip(reason="later")
def test_skipped():
    pass
P
printf 'def test_adds():\n    assert 1 + 1 == 2\n' > tests/test_cart_extra.py
cp tests/test_cart_extra.py tests/unit/test_login.py
touch tests/__init__.py tests/unit/__init__.py
cat > vtc.yml <<'Y'
version: 1
gates:
  check:
    steps:
      - id: strict
        run: pytest tests
        split:
          by: spec
          shards: 2
          files: ["tests/**/test_*.py"]
          command: pytest {specs} --junitxml={results}/junit.xml
Y
same pytest 2
prove pytest strict 2 0
BREAK=1 prove pytest-failing strict 2 1

project rspec
mkdir -p spec/unit
export GEM_HOME=$RUNNER_TEMP/gems PATH=$RUNNER_TEMP/gems/bin:$PATH
gem install --no-document rspec:3.13.2 rspec_junit_formatter:0.6.0 > "$out/gem.txt" 2>&1
cat > spec/cart_spec.rb <<'R'
RSpec.describe "Cart" do
  it("adds") { expect(1 + 1).to eq(2) }
  it("breaks") { expect(ENV["BREAK"]).to be_nil }
  xit("later") { }
  context("nested") { it("adds") { expect(1).to eq(1) } }
end
R
cat > spec/unit/shared.rb <<'R'
RSpec.shared_examples "counts" do
  it("counts") { expect(1).to eq(1) }
end
R
cat > spec/unit/login_spec.rb <<'R'
require_relative "shared"
RSpec.describe("Login") { include_examples "counts"; it_behaves_like "counts" }
R
cat > vtc.yml <<'Y'
version: 1
gates:
  check:
    steps:
      - id: strict
        run: rspec
        split:
          by: spec
          shards: 2
          list: git ls-files 'spec/*_spec.rb'
          command: rspec {specs} --format RspecJunitFormatter --out {results}/rspec.xml
Y
same rspec 2
prove rspec strict 2 0
BREAK=1 prove rspec-failing strict 2 1

project wdio
mkdir -p test
echo '{"private":true,"type":"module"}' > package.json
npm install --no-fund --no-audit @wdio/cli@9 @wdio/local-runner@9 @wdio/mocha-framework@9 @wdio/junit-reporter@9 > "$out/wdio-install.txt" 2>&1
cat > wdio.conf.js <<'J'
export const config = {
  runner: 'local', specs: ['./test/**/*.js'], maxInstances: 2, logLevel: 'error', framework: 'mocha', mochaOpts: { retries: 1 },
  capabilities: [{ browserName: 'chrome', 'goog:chromeOptions': { args: ['--headless=new', '--no-sandbox'] } }],
  reporters: [['junit', { outputDir: process.env.JUNIT_DIR, outputFileFormat: (o) => `wdio-${o.cid}.xml` }]],
}
J
cat > test/cart.js <<'J'
import assert from 'node:assert'
describe('Cart', () => {
  it('adds', () => assert.equal(1 + 1, 2))
  it('breaks', () => assert.equal(process.env.BREAK, undefined))
  it.skip('later', () => {})
  describe('nested', () => { it('adds', () => {}) })
})
J
cat > test/login.js <<'J'
import assert from 'node:assert'
let n = 0
describe('Login', () => { it('retries', () => assert.equal(++n, 2)) })
J
cat > vtc.yml <<'Y'
version: 1
gates:
  check:
    steps:
      - id: strict
        run: npx wdio run wdio.conf.js
        split:
          by: spec
          shards: 2
          files: ["test/**/*.js"]
          each: --spec {}
          command: JUNIT_DIR={results} npx wdio run wdio.conf.js {specs}
Y
same wdio 2
prove wdio strict 2 0
BREAK=1 prove wdio-failing strict 2 1

cp -r "$GITHUB_WORKSPACE/internal/split/spec/testdata/project" "$work/cypress"
cd "$work/cypress" || exit 1
prove cypress e2e 2 0
prove cypress-broken broken 2 1
/bin/rm -r broken .vtc
mkdir -p src other "$out/component"
echo "it('mounts', () => {})" | tee src/a.cy.js > other/o.cy.js
printf '<!DOCTYPE html><html><body><div data-cy-root></div></body></html>' > index.html
cp "$here/cypress/record.js" .
cat > component.config.js <<'J'
const { defineConfig } = require('cypress')
const http = require('http')
const page = `<!DOCTYPE html><html><head></head><body><div data-cy-root></div><script>
const C = (window.Cypress = parent.Cypress)
C.onSpecWindow(window, [{ load: () => import('/__cypress/src/spec.js'), absolute: 'x', relative: 'x', relativeUrl: '/__cypress/src/spec.js' }])
C.action('app:window:before:load', window)
</script></body></html>`
module.exports = defineConfig({
  component: {
    supportFile: false, indexHtmlFile: 'index.html', specPattern: '**/*.cy.js',
    devServer: async () => {
      const server = http.createServer((req, res) => {
        const js = req.url.includes('spec.js')
        res.setHeader('content-type', js ? 'text/javascript' : 'text/html')
        res.end(js ? "it('mounts', () => { expect(1).to.equal(1) })" : page)
      })
      await new Promise((ok) => server.listen(0, '127.0.0.1', ok))
      return { port: server.address().port, close: (done) => server.close(done) }
    },
  },
  e2e: { supportFile: false, specPattern: 'other/**/*.cy.js' },
})
J
timeout 90 node record.js "$out/component/results.json" --component --config-file component.config.js > "$out/component/log.txt" 2>&1
grep -n 'Specs:' -A3 "$out/component/log.txt"
exit "$wrong"
