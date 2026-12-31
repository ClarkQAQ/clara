# Clara Code

Clara Code brings Clara into your terminal or [editor](acp.md). Describe a feature in your own words, review her plan, then follow along as she edits files and runs tests on your machine. Use your own model provider or sign in with a Clara Cloud account.

## Quick start

1. [Install Clara Code](installation.md) for your platform and open a terminal in your project.
2. Run `clara-code`, or pass a directory with `clara-code --cwd /path/to/project`.
3. Choose **Configure a model provider** to enter a URL, protocol, model ID and any required key. For **Sign in with Clara Cloud**, confirm the server address and [choose Browser or Device code](usage.md#using-clara-cloud). Over SSH, you can approve the code on your phone or computer.
4. Ask a concrete question such as *“Where does this project validate incoming requests? Show the relevant tests.”* Press Enter to send it.

New conversations start in Plan mode by default. Review the proposal before approving changes. Ask Clara to inspect the changed files or run the relevant checks. The terminal keeps completed output in its normal scrollback.

![Clara Code looking up a Go function to explain why a queue accepts duplicate jobs](images/demo.png)

## Pick a workflow

| Goal | Start here |
| --- | --- |
| Reopen a project conversation | [Resume, fork or rewind](usage.md#sessions-and-input-history) |
| Work in the same shell as Clara | [Shared terminal windows](terminals.md) |
| Combine tools in JavaScript or resume a script | [Code Mode and handoff](core.md#code-mode-and-handoff) |
| Edit global or project preferences | [`/config`](configuration.md#edit-saved-preferences) |
| Work in an editor | [Run an ACP agent](acp.md) |
| Let a Cloud agent use files and commands on this computer | [Start the device connector](../device-agent/README.md) |
| Build or extend Clara Code | [Development](development.md) · [Go packages](core.md) · [Prompt assembly](prompts.md) |

To explore the terminal without configuring a provider, run `clara-code --demo`. It uses a local test model. Exit with `/exit` and launch `clara-code` for a real session.
