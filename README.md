<!-- markdownlint-disable no-inline-html -->

# myoo-eval

<h1 align="center"><samp>
μ&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;<br>
&nbsp;\&nbsp;&nbsp;&nbsp;&nbsp;<br>
&nbsp;&nbsp;🐄💨
</samp></h1>

Main repository for [μ-eval](https://github.com/myoo-ai/eval), which tests whether agent skills do their job.

See <https://github.com/myoo-ai> for the whats and whys.

`myoo-eval` runs coding agents (omp, Claude Code, pi, Codex and Antigravity, or a CLI you define) on your test cases twice, once with your skills installed and once without them. It grades both runs and tells you whether the skills produce the right output, and whether the agent needs them at all. Every agent runs Claude Sonnet 5.5 unless you pin another model.

## Installation

```prompt
Can you install https://github.com/myoo-ai/eval globally?
```

For manual installation, build with Go 1.27 or newer:

```bash
go install github.com/myoo-ai/eval/cmd/myoo-eval@latest
```

CI/CD also creates a release on every tag. You can download the latest release [on the releases page](https://github.com/myoo-ai/eval/releases/latest).

## Usage

```bash
cd my-skills-repo
myoo-eval init                    # creates evals/ with eval.yml and 2 example cases
myoo-eval check                   # validates the suite and lints the skills, no agent runs
myoo-eval verify <case> [dir]     # runs a case's graders on its workspace or your solution, no agent
myoo-eval doctor                  # checks the sandbox and finds the installed harnesses
myoo-eval run -v                  # runs every case in every arm, shows what each agent does
myoo-eval show latest             # transcripts and grades of the last run
```

A suite is an `eval.yml` plus one directory per case:

```yaml
# evals/eval.yml
install:
  plugin: ..
harnesses: [claude, omp]
arms: [with, none]
runs: 3
```

```yaml
# evals/greet/case.yml
prompt: Write a greeting for Kevin into greeting.txt.
skills: [greet-pirate]
graders:
  - file: greeting.txt
    match: ^Ahoy
  - skill: greet-pirate
  - judge: The reply tells the user where the greeting was saved.
```

Graders check the final reply, the transcript, tool calls, files in the workspace, the commands the agent ran against stubbed CLIs, the hosts it tried to reach, a shell command, or a judge model's verdict. Shell graders see the workspace before and after the agent, plus a hidden `eval/` directory for tests the agent must not read. Trigger cases (`kind: trigger`) check that a prompt loads the right skills, or none. The [suite reference](docs/suite.md) lists every field.

When a run fails, the agent gets a retry prompt in the same session, up to 3 tries. Limits per try on time and tokens, and on the lines a run may change, fail a run that goes past them.

The report gives a verdict per harness: the skills help, hurt, make no difference, or the cases are too few to tell. Below the verdict it lists pass rates per case on the first try and after the last, how often each skill loaded when it should (and when it should not), what each arm cost in tokens and time, the size of each arm's diffs, and the graders that never fail.

## Sandbox

Every run gets a fresh home and workspace in a temp directory. Seatbelt (macOS) or bubblewrap (Linux) confines the agent to them. A local proxy lets the agent reach only the model API and the hosts listed under `network.allow`, and logs everything else it tried. Run `myoo-eval sandbox -- <command>` to see what a command can reach.

The agent never gets your harness configuration. It gets only the model credentials from your environment, such as `ANTHROPIC_API_KEY`, `CLAUDE_CODE_OAUTH_TOKEN` or `OPENAI_API_KEY`, and for omp the provider token from `omp token`.
