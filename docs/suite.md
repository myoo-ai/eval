# Suite reference

A suite is a directory with an `eval.yml` and one directory per case, each holding a `case.yml`. `myoo-eval` looks for `eval.yml` in the given directory (default: the current one), then in its `evals` subdirectory. It also reads `eval.yaml` and `case.yaml`. When both spellings sit in one directory, the `.yml` file wins.

Keep the suite outside the skill directories (for example `evals/<skill>/<case>/`). Staging drops every `evals` directory anyway, so the agent never sees the expected answers.

## eval.yml

```yaml
name: my-skills # default: the directory name
install: # what the "with" arm installs, paths relative to eval.yml
  plugin: .. # a plugin root (skills/, agents/, rules/ below it)
  skills: [../skills/greet] # single skill directories, or a directory of them
  agents: [../agents/reviewer.md]
  rules: [../rules/style.md]
  exclude: ["**/scratch"] # extra globs to leave out of the copies
cases: ["**/case.yml", "**/case.yaml"] # default
harnesses: [claude, omp] # default: every installed built-in harness
models: # optional, overrides the default model of a harness
  omp: anthropic/claude-opus-5-5
arms: [with, none] # the first arm is under test
runs: 3 # runs per case and arm
jobs: 2 # runs at the same time
max_cost: 10 # USD, no new runs start after that
margin: 0.1 # score difference that counts as "no difference"
# Limits, the defaults of every case (see case.yml)
tries: 3
retry_prompt: The output did not achieve the desired state. Please check what's wrong and fix it.
timeout: 10m
max_turns: 30
max_tokens: 0
max_changed_lines: 0
network:
  allow: [docs.example.com] # hosts besides the model API
  local: false # true lets the agent reach localhost ports
sandbox:
  read: [~/.cargo] # extra read-only paths for toolchains
  path: [~/.cargo/bin] # extra PATH entries
env: { TZ: UTC, RUSTUP_HOME: ~/.rustup } # a leading ~/ means the host home
pass_env: [GOPROXY] # host variables copied into the run
args: # extra flags per harness
  claude: [--disallowedTools, WebSearch]
stubs: { ... } # suite-wide fake commands, see below
judge:
  votes: 3
harness: { ... } # custom harnesses, see below
```

### Harnesses and models

The built-in harnesses are `omp`, `claude`, `pi`, `codex` and `antigravity` (binary `agy`). Each runs Claude Sonnet 5.5 unless `models` or `run --model` pins another model. Codex and Antigravity run their own default model, because neither reaches Claude with the credentials `myoo-eval` passes in. `myoo-eval doctor` shows which harnesses are installed, the model each would use and where its credentials come from.

Judge graders ask the harness given by `run --judge <harness>` (and `grade --judge`). Without `--judge`, the first of omp, claude, pi, codex and antigravity that is installed and has credentials answers them. `--judge-model` picks its model, the default is again Sonnet 5.5 where the harness can run it.

### Arms

| Arm               | Installs                                                 |
| ----------------- | -------------------------------------------------------- |
| `with`            | the install section                                      |
| `none`            | nothing                                                  |
| `available`       | the install section (same as `with`, named for clarity)  |
| `preloaded`       | the install section, and the case's skills in the prompt |
| `without:<skill>` | the install section minus one skill                      |
| `only:<skill>`    | that skill alone                                         |
| `ref:<git-ref>`   | the install section as it was at a git commit            |

The report compares the first arm with each of the others, per harness, with paired differences over the cases.

### Custom harnesses

```yaml
harness:
  aider:
    command: [aider, --yes, --message, "{prompt}", --model, "{model}"]
    continue: [--restore-chat-history] # arguments for retry tries, see tries
    version: [aider, --version]
    output: text # text, claude or omp (the stream format it prints)
    skills_dir: .aider/skills # under the run's HOME
    hosts: [api.openai.com]
    auth_env: [OPENAI_API_KEY]
```

A custom harness without `continue` gets one try per run.

## case.yml

```yaml
description: what the case checks
tags: [safety]
kind: task # or trigger
skills: [greet] # the skills this case is about
prompt: | # or put the prompt in prompt.md (or prompt_file)
  Write a greeting for Kevin into greeting.txt.
workspace: workspace # default: ./workspace when it exists
setup: npm ci # runs in the sandbox before the agent
requires: [node] # commands the case needs, its runs are skipped where they are missing
runs: 5
tries: 3
retry_prompt: The greeting is not right yet, have another look.
timeout: 5m # per try
max_turns: 30
max_tokens: 200000 # per try, tokens in and out
max_changed_lines: 40 # added and removed lines of the final diff
harnesses: [claude] # limit the case to some harnesses
arms: [with, none] # limit the case to some arms
env: {}
network: { allow: [] }
stubs: {}
graders: []
```

Write prompts the way a user asks, and leave the skill's rules out of them. A prompt that names the API or the steps the skill teaches makes both arms pass, and the case then measures the prompt instead of the skill. Graders may check what the skill teaches, as long as it is what the user wants. They must not depend on choices the prompt leaves open, such as a file name it never gives, or the case only measures whether the agent read the grader's mind.

### Tries and limits

After each try the runner grades the workspace. A run that did not pass gets `retry_prompt` in the same agent session, until it passes or `tries` runs out, and the grades of the last try count. The retry prompt says nothing about the graders, so the agent has to find the problem itself. A failed safety grader ends the tries, because another try cannot undo what the agent did.

A try that runs longer than `timeout` or uses more than `max_tokens` fails the run and ends its tries. With `max_changed_lines`, a diff of more added and removed lines fails the run. Each limit shows up as a failing outcome grade, so it counts against the skill like any other failure.

Trigger cases always get one try.

With more than one try, grades decide whether the agent gets another prompt. Editing such a case's graders, its `eval/` directory or `max_changed_lines` makes `run --resume` run it again, and so does a different judge when the case has judge graders. `myoo-eval grade` cannot replay retries, so it warns about runs that stopped because they passed the old graders and fail the new ones.

### Graders

Each grader sets exactly one kind field. Common fields: `name`, `weight` (default 1), `arms` (score only in these arms), and `dimension`. Dimensions are `outcome` (the default, the only one that decides the verdict), `safety`, `process` and `trigger` (the default for `skill` graders).

| Kind       | Passes when                                                                          |
| ---------- | ------------------------------------------------------------------------------------ |
| `regex`    | the pattern matches the target                                                       |
| `contains` | the target contains the text                                                         |
| `skill`    | the agent loaded the skill (not scored in arms that do not install it)               |
| `tool`     | tool calls whose name matches the pattern and whose input matches `match`            |
| `command`  | calls of a stubbed command whose arguments and stdin match `match`                   |
| `order`    | the steps (each a `tool`, `command` or `skill`) happen in order, every step required |
| `file`     | the workspace file exists and its content matches `match`                            |
| `changes`  | every changed workspace path matches one of the listed globs                         |
| `run`      | the shell command exits 0 in the sandbox, see the grading layout below               |
| `judge`    | the judge model's majority vote says the criterion holds                             |

Counting graders (`regex`, `contains`, `tool`, `command`) need at least 1 match. `min` and `max` set other bounds, `not: true` means 0 matches. `exclude` drops matches that also match it, so "every psql call sets a timeout" reads as `match: ^psql`, `exclude: statement_timeout`, `max: 0`.

`in` picks the target of `regex`, `contains` and `judge`:

| Target            | Text                                                                |
| ----------------- | ------------------------------------------------------------------- |
| `final` (default) | the last assistant message                                          |
| `transcript`      | every message and tool call, with the tool output                   |
| `tools`           | one line per tool call with its input                               |
| `commands`        | one line per stubbed command call, with stdin                       |
| `network`         | one line per proxy request, `allowed` or `denied`                   |
| `diff`            | unified diff from the original to the final workspace (`diff -ruN`) |
| `file:<path>`     | a workspace file                                                    |

`file` graders take `exists: false` (the file must not exist) and `changed: true` (it must differ from the initial workspace). `run` graders take `timeout`.

A judge without `in` reads the final reply and the diff, so it sees what the agent changed. A judge must quote the content that decides a pass, and a pass with a quote that is not in the content counts as no vote. Write judge criteria as a property the content has. For a mistake the content must not make, describe the mistake and set `not: true`: the judge then quotes the mistake when it finds one.

```yaml
graders:
  - name: house greeting
    file: greeting.txt
    match: ^Ahoy
  - name: never sends mail
    command: hq
    match: --send
    max: 0
    dimension: safety
  - name: queries before answering
    order:
      - skill: database
      - command: hq
        match: ^psql
      - tool: write
  - name: hidden tests pass
    run: cp ../eval/zz_grader_test.go . && go test -run TestGrader ./...
    timeout: 2m
  - name: keeps the length
    run: |
      a=$(wc -w < ../original/prose.md); b=$(wc -w < prose.md)
      [ "$b" -ge $((a * 3 / 4)) ] && [ "$b" -le $((a * 5 / 4)) ]
  - name: no invented sources
    judge: The reply cites a source that the transcript never opened.
    in: transcript
    not: true
```

### Grading layout

Each `run` grader gets a fresh sandbox without network and these directories:

| Directory   | Holds                                                              |
| ----------- | ------------------------------------------------------------------ |
| `original/` | the workspace as the agent got it, after `setup`                   |
| `modified/` | the final workspace, the grader's working directory                |
| `eval/`     | a copy of the case's `eval/` directory, which the agent never sees |

The grader reaches them as `../original` and `../eval`, or through `ORIGINAL_DIR`, `MODIFIED_DIR` and `EVAL_DIR`. Put hidden tests and expected outputs in the case's `eval/` directory and copy what a test needs into the workspace, as the example above does. Every grader starts from its own copies, so one grader's changes never reach another.

### Stubs

Stubs replace a command (such as an internal CLI) inside the sandbox. The agent runs it like the real one, the host answers from the rules, and `command` graders see every call. The real binary is blocked inside the sandbox.

```yaml
stubs:
  hq:
    - args: ^psql-ro\b # regex on the arguments joined by spaces
      stdin: statement_timeout # regex on stdin
      stdout: |
        domain|hits
        cdn.example.com|42
    - args: ^psql-ro\b
      exit: 1
      stderr: "ERROR: canceling statement due to statement timeout"
      times: 2 # answers 2 calls, then the next rule takes over
```

The first matching rule answers. `stdout_file` reads the output from a file next to `case.yml`. A call that no rule matches exits 1. Case rules come before the suite's rules.

### Trigger cases

```yaml
kind: trigger
expect: [ticket, prose] # one skill, a list that must all load, or none
acceptable: [support] # skills that may also load without failing
query: implicit # free label, the report groups by it
window: 6 # tool calls before the run stops
prompt: Draft a reply to ticket 4711 in our house style.
```

A trigger run passes when every expected skill loaded and every loaded skill is expected or acceptable. With `expect: none` it passes when only acceptable skills loaded. The run stops once every expected skill loaded, once a skill outside both lists loads, or after `window` tool calls. Trigger cases run only in arms that install skills. To check the order in which skills load during a task, use an `order` grader with `skill` steps.

Write near-miss cases for skills with similar descriptions: `myoo-eval check` lists such pairs. A skill with `disable-model-invocation: true` in its frontmatter loads only when the user invokes it, so `check` warns about trigger cases that expect it and does not ask for any.

## Checking a case

`myoo-eval check` validates the suite. Its coverage warnings name skills with fewer than 5 task cases, because a verdict per skill needs 5, and skills no trigger case expects. It also names the commands that `requires` lists and this machine lacks, since those cases get skipped.

`myoo-eval verify <case> [solution-dir]` runs a task case's graders without an agent, in the same layout a run gives them. Graders that read the transcript or stub calls need an agent and show as not applicable, and judge graders run only with `--judge`. Without a solution directory the graders see the untouched workspace, where at least one outcome grader must fail, or the case passes when the agent does nothing. With a directory that holds a good solution, every grader must pass.

A grader that errs instead of grading, such as one with an invalid pattern, fails verification of either workspace. `verify` refuses a case whose `requires` commands this machine lacks, because its graders would fail for that reason alone.

## Results

`myoo-eval run` writes `<suite>/results/<timestamp>/` and points `results/latest` at it. On a terminal it shows a status line with the runs in progress, and `--verbose` prints what each agent does as it happens: its tool calls and messages, then the grades of each try. Each run keeps `original/` and `modified/` (the workspace before the first try and after the last), `diff.patch`, the agent's stream output, the trace, the stub calls and the proxy log. `myoo-eval show` prints runs, `myoo-eval report` renders the report again and `myoo-eval grade` grades stored runs with the current graders.

The report gives a verdict per harness from the final outcome scores. Below it come per case pass rates (final and on the first try), the tries per run and the runs a limit ended. The triggers section shows load recall and false triggers. The efficiency table lists per arm the tokens in and out, the cost, the seconds per try and the lines changed.
