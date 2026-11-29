# Builds and tests bd with nothing but Docker on the host.
#
# Build bd.exe into dist/windows-amd64 (from PowerShell):
#   $env:BD_COMMIT = git rev-parse HEAD
#   $env:BD_BRANCH = git branch --show-current
#   docker buildx bake
#
# Check for references to the original project's infrastructure:
#   docker buildx bake guard
#
# Run the test suite, or one package with its flags:
#   docker buildx bake test
#   $env:BD_TEST_ARGS = "./internal/config/..."; docker buildx bake test
#
# Every test run writes dist/test-report/: test.json (go test -json),
# summary.txt (failures, wall time, slowest packages and tests) and exit-code.
# -p and -parallel default to min(CPUs, available memory / 3.5 GiB), at least 1
# (a 4-way run used ~14 GiB, so each slot is budgeted 3.5 GiB). The run prints
# the choice as "cpus=X mem=Y -> N". Force a value with BD_TEST_PARALLEL:
#   $env:BD_TEST_PARALLEL = "8"; docker buildx bake test
# Use --progress=plain to see the full test output in the terminal.

variable "BD_COMMIT" {
  default = ""
}

variable "BD_BRANCH" {
  default = ""
}

variable "BD_TEST_ARGS" {
  default = ""
}

# Test parallelism for go test -p and -parallel. Empty means min(CPUs, memory
# budget); see scripts/test.sh.
variable "BD_TEST_PARALLEL" {
  default = ""
}

group "default" {
  targets = ["guard", "windows-amd64"]
}

target "guard" {
  target = "guard"
  output = ["type=cacheonly"]
}

target "windows-amd64" {
  target = "windows-amd64"
  args = {
    BD_COMMIT = BD_COMMIT
    BD_BRANCH = BD_BRANCH
  }
  output = ["type=local,dest=dist/windows-amd64"]
}

# "test" runs the suite once and does two things with it: exports the report
# and fails when any test failed. Both targets share one test-run build.
group "test" {
  targets = ["test-report", "test-gate"]
}

target "test-report" {
  target = "test-report"
  args = {
    BD_TEST_ARGS     = BD_TEST_ARGS
    BD_TEST_PARALLEL = BD_TEST_PARALLEL
  }
  output = ["type=local,dest=dist/test-report"]
}

target "test-gate" {
  target = "test-gate"
  args = {
    BD_TEST_ARGS     = BD_TEST_ARGS
    BD_TEST_PARALLEL = BD_TEST_PARALLEL
  }
  output = ["type=cacheonly"]
}
