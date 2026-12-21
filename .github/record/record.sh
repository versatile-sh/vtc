set -u
here=$(cd "$(dirname "$0")" && pwd)
out=$RUNNER_TEMP/record
mkdir -p "$out"/{cypress,junit}
cy=$RUNNER_TEMP/cy
cp -r internal/split/spec/testdata/project "$cy"
cp "$here/cypress/record.js" "$cy/record.js"
cd "$cy"
run() { name=$1; shift; timeout 180 node record.js "$out/cypress/$name.json" "$@" > "$out/cypress/$name.log" 2>&1; echo "$name exit $?" | tee -a "$out/cypress/exits.txt"; }
run green
run broken --config 'specPattern=broken/*.cy.js'
run nospec --spec 'cypress/none/*.cy.js'
run badflag --browser nosuchbrowser
printf "it('kills the browser', () => { cy.task('kill') })\n" > cypress/e2e/zcrash.cy.js
cat > crash.config.js <<'CFG'
module.exports = { video: false, e2e: { supportFile: false, setupNodeEvents(on) { on('task', { kill() { require('child_process').spawnSync('pkill', ['-9', '-f', 'type=renderer']); return null } }) } } }
CFG
run crash --config-file crash.config.js --spec cypress/e2e/zcrash.cy.js,cypress/e2e/retry.cy.js
rm cypress/e2e/zcrash.cy.js
mkdir -p src
echo "it('mounts', () => {})" > src/a.cy.js
printf '<!DOCTYPE html><html><body><div data-cy-root></div></body></html>' > index.html
cp "$here/cypress/component.config.js" component.config.js
run component --component --config-file component.config.js
echo "DISPLAY=[${DISPLAY:-}]" > "$out/cypress/parallel.txt"
for i in 1 2 3; do
  timeout 180 node record.js "$out/cypress/par-a$i.json" --spec cypress/e2e/pass.cy.js > "$out/cypress/par-a$i.log" 2>&1 & a=$!
  timeout 180 node record.js "$out/cypress/par-b$i.json" --spec cypress/e2e/retry.cy.js > "$out/cypress/par-b$i.log" 2>&1 & b=$!
  wait $a; x=$?; wait $b; echo "round $i: $x $?" >> "$out/cypress/parallel.txt"
done
export CYPRESS_VIDEOS_FOLDER="$RUNNER_TEMP/e2e#1-files/videos" CYPRESS_SCREENSHOTS_FOLDER="$RUNNER_TEMP/e2e#1-files/screenshots"
run hashfolder
unset CYPRESS_VIDEOS_FOLDER CYPRESS_SCREENSHOTS_FOLDER

j=$RUNNER_TEMP/junit-src
mkdir -p "$j/py/tests/unit" "$j/rb/spec/unit" "$j/wd/test"
cd "$j/py"
python3 -m venv v && v/bin/pip -q install pytest==9.0.2 pytest-rerunfailures==16.1
cat > tests/test_cart.py <<'PY'
import pytest
class TestCart:
    class TestNested:
        def test_total(self):
            assert 1 + 1 == 2
    def test_fails(self):
        assert "left" == "right"
@pytest.mark.parametrize("n", [1, 2])
def test_param(n):
    assert n
@pytest.mark.skip(reason="later")
def test_skipped():
    pass
PY
cat > tests/unit/test_login.py <<'PY'
import pytest
from tests.test_cart import TestCart
@pytest.fixture
def broken():
    raise RuntimeError("no fixture")
def test_error(broken):
    pass
PY
echo 'def test_x(:' > tests/unit/test_syntax.py
echo 'x = 1' > tests/unit/test_empty.py
touch tests/__init__.py tests/unit/__init__.py
v/bin/pytest tests/test_cart.py tests/unit/test_login.py --junitxml="$out/junit/pytest.xml" > "$out/junit/pytest.log" 2>&1
v/bin/pytest tests/test_cart.py tests/unit/test_login.py -o junit_family=xunit1 --junitxml="$out/junit/pytest-xunit1.xml" >> "$out/junit/pytest.log" 2>&1
v/bin/pytest tests/test_cart.py tests/unit/test_syntax.py tests/unit/test_empty.py --junitxml="$out/junit/pytest-collect.xml" >> "$out/junit/pytest.log" 2>&1

cd "$j/rb"
export GEM_HOME=$RUNNER_TEMP/gems PATH=$RUNNER_TEMP/gems/bin:$PATH
gem install --no-document rspec:3.13.2 rspec_junit_formatter:0.6.0 > "$out/junit/gem.log" 2>&1
cat > spec/cart_spec.rb <<'RB'
RSpec.describe "Cart" do
  it("adds") { expect(1 + 1).to eq(2) }
  it("fails") { expect("left").to eq("right") }
  xit("later") { }
  context("nested") { it("adds") { expect(1).to eq(1) } }
end
RB
cat > spec/unit/shared.rb <<'RB'
RSpec.shared_examples "counts" do
  it("counts") { expect(1).to eq(1) }
end
RB
cat > spec/unit/login_spec.rb <<'RB'
require_relative "shared"
RSpec.describe("Login") { include_examples "counts"; it_behaves_like "counts" }
RB
echo 'RSpec.describe("x") do' > spec/unit/syntax_spec.rb
rspec spec/cart_spec.rb spec/unit/login_spec.rb --format RspecJunitFormatter --out "$out/junit/rspec.xml" > "$out/junit/rspec.log" 2>&1
rspec spec/cart_spec.rb spec/unit/syntax_spec.rb --format RspecJunitFormatter --out "$out/junit/rspec-load.xml" >> "$out/junit/rspec.log" 2>&1

cd "$j/wd"
echo '{"private":true,"type":"module"}' > package.json
npm install --no-fund --no-audit @wdio/cli@9 @wdio/local-runner@9 @wdio/mocha-framework@9 @wdio/junit-reporter@9 > "$out/junit/wdio-install.log" 2>&1
cat > wdio.conf.js <<'JS'
export const config = {
  runner: 'local', specs: ['./test/**/*.js'], maxInstances: 2, logLevel: 'error', framework: 'mocha', mochaOpts: { retries: 1 },
  capabilities: [{ browserName: 'chrome', 'goog:chromeOptions': { args: ['--headless=new', '--no-sandbox'] } }],
  reporters: [['junit', { outputDir: process.env.JUNIT_DIR, outputFileFormat: (o) => `wdio-${o.cid}.xml` }]],
}
JS
cat > test/cart.js <<'JS'
import assert from 'node:assert'
describe('Cart', () => {
  it('adds', () => assert.equal(1 + 1, 2))
  it('fails', () => assert.equal('left', 'right'))
  it.skip('later', () => {})
  describe('nested', () => { it('adds', () => {}) })
})
JS
echo "import assert from 'node:assert'
let n = 0
describe('Login', () => { it('retries', () => assert.equal(++n, 2)) })" > test/login.js
echo "describe('x', () => {" > test/syntax.js
JUNIT_DIR="$out/junit" timeout 300 npx wdio run wdio.conf.js --spec test/cart.js --spec test/login.js > "$out/junit/wdio.log" 2>&1
JUNIT_DIR="$out/junit/syntax" timeout 300 npx wdio run wdio.conf.js --spec test/syntax.js > "$out/junit/wdio-syntax.log" 2>&1
exit 0
