package main

import (
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/alecthomas/kong"
	"github.com/anmitsu/go-shlex"

	"github.com/buildkite/cli/v3/cmd/help"
)

// TestHelpTopicCommandsParse stops help topics from drifting away from the
// CLI: every bk command in a topic's sh code blocks must parse, with valid
// commands, flags, enum values and required arguments.
func TestHelpTopicCommandsParse(t *testing.T) {
	parser, err := newKongParser(&CLI{})
	if err != nil {
		t.Fatal(err)
	}
	for _, topic := range help.Topics() {
		t.Run(topic.Name, func(t *testing.T) {
			// "bk help <name>" shows a topic in place of the help of a
			// command with the same name, so the topic must link to it.
			for _, command := range parser.Model.Children {
				if command.Name != topic.Name && !slices.Contains(command.Aliases, topic.Name) {
					continue
				}
				if link := "`bk " + command.Name + " --help`"; !strings.Contains(topic.Body, link) {
					t.Errorf("topic replaces the help of command %q, so it must link to %s", command.Name, link)
				}
			}

			// Each section must have its own name, so that each one can be read.
			seen := map[string]bool{}
			for _, section := range topic.Sections {
				if section.Name == "" || seen[section.Name] {
					t.Errorf("section %q: name %q is empty or not unique", section.Title, section.Name)
				}
				seen[section.Name] = true
			}

			// References such as `bk help hosted-queues find-the-cluster` in
			// the prose must use the full name of a section that exists. Only
			// a full name always shows the section, because a subcommand comes
			// before a part of a name.
			for _, ref := range helpSectionRef.FindAllStringSubmatch(topic.Body, -1) {
				i := slices.IndexFunc(help.Topics(), func(other help.Topic) bool { return other.Name == ref[1] })
				if i < 0 {
					t.Errorf("%s: no topic %q", ref[0], ref[1])
				} else if !slices.ContainsFunc(help.Topics()[i].Sections, func(s help.Section) bool { return s.Name == ref[2] }) {
					t.Errorf("%s: no section with the full name %q", ref[0], ref[2])
				}
			}

			commands := topicCommands(t, topic.Body)
			if len(commands) == 0 {
				t.Fatal("topic has no bk commands in sh code blocks")
			}
			for _, args := range commands {
				p, err := newKongParser(&CLI{}, kong.Writers(io.Discard, io.Discard), kong.Exit(func(int) {}))
				if err != nil {
					t.Fatal(err)
				}
				if _, err := p.Parse(args); err != nil {
					t.Errorf("bk %s: %v", strings.Join(args, " "), err)
				}
			}
		})
	}
}

var helpSectionRef = regexp.MustCompile("`bk help ([a-z0-9][a-z0-9-]*) ([a-z0-9][a-z0-9-]*)`")

// topicCommands returns the arguments of each bk command in the sh code
// blocks of a topic. A command starts a line or a $(...), and ends at a pipe,
// a redirection, or the end of the $(...). Other code blocks and other uses
// of bk fail the test, so that no example escapes the check.
func topicCommands(t *testing.T, body string) [][]string {
	var commands [][]string
	inFence, inShell := false, false
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "~~~") {
			t.Fatalf("code block %q: use ``` fences", line)
		}
		if lang, ok := strings.CutPrefix(line, "```"); ok {
			if !inFence && lang != "sh" && lang != "yaml" {
				t.Fatalf("code block %q: use sh for commands or yaml for pipelines", line)
			}
			inFence, inShell = !inFence, !inFence && lang == "sh"
			continue
		}
		if !inShell || !strings.Contains(line, "bk ") {
			continue
		}

		command, ok := strings.CutPrefix(line, "bk ")
		if !ok {
			_, command, ok = strings.Cut(line, "$(bk ")
			if !ok {
				t.Fatalf("%q: start bk commands at the start of a line or in $(...)", line)
			}
			command, _, _ = strings.Cut(command, ")")
		}
		command, _, _ = strings.Cut(command, "|")

		args, err := shlex.Split(command, true)
		if err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		// A redirection, such as "< file", is for the shell, not for bk.
		// Remove each operator with its file and check the other arguments.
		// shlex does not report quoting, so a quoted "<" or ">" would look
		// like a redirection and hide the argument after it.
		for _, quoted := range []string{`"<"`, `">"`, `'<'`, `'>'`} {
			if strings.Contains(command, quoted) {
				t.Fatalf("%q: do not use %s as a value; the check reads it as a redirection", line, quoted)
			}
		}
		for i := 0; i < len(args); i++ {
			if args[i] == "<" || args[i] == ">" {
				args = append(args[:i], args[min(i+2, len(args)):]...)
				i--
			}
		}
		commands = append(commands, args)
	}
	return commands
}

func TestHelpCommand(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("BK_TELEMETRY", "false")

	// "bk help" alone shows the root help and the list of topics.
	code, stdout, stderr := runCLI(t, "help")
	if code != 0 || !strings.HasPrefix(stdout, "Usage: bk ") || !strings.Contains(stdout, "Help topics:\n  agent ") {
		t.Errorf("help: exit=%d stdout=%.80q stderr=%s", code, stdout, stderr)
	}

	code, stdout, stderr = runCLI(t, "help", "hosted-queues")
	if code != 0 || !strings.HasPrefix(stdout, "# Create and use hosted queues\n") {
		t.Errorf("help hosted-queues: exit=%d stdout=%.80q stderr=%s", code, stdout, stderr)
	}

	// A topic replaces the help of the command with its name, but not the
	// help of its subcommands.
	code, stdout, stderr = runCLI(t, "help", "auth")
	if code != 0 || !strings.HasPrefix(stdout, "# Log in and select an organization\n") {
		t.Errorf("help auth: exit=%d stdout=%.80q stderr=%s", code, stdout, stderr)
	}
	// "login" is also a word of the section "check-the-login", and "use"
	// (an alias of switch) is a word of "use-a-token-in-ci-and-scripts".
	for args, want := range map[string]string{"auth login": "Usage: bk auth login", "auth use": "Usage: bk auth switch"} {
		code, stdout, stderr = runCLI(t, append([]string{"help"}, strings.Fields(args)...)...)
		if code != 0 || !strings.HasPrefix(stdout, want) {
			t.Errorf("help %s: exit=%d stdout=%.80q stderr=%s", args, code, stdout, stderr)
		}
	}
	// "errors" is also a valid endpoint argument of "bk api", but it is not
	// a subcommand, so it selects the section.
	code, stdout, stderr = runCLI(t, "help", "api", "errors")
	if code != 0 || !strings.HasPrefix(stdout, "## Handle errors\n") {
		t.Errorf("help api errors: exit=%d stdout=%.80q stderr=%s", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, "help", "auth", "headless")
	if code != 0 || !strings.HasPrefix(stdout, "## Log in on a headless machine\n") {
		t.Errorf("help auth headless: exit=%d stdout=%.80q stderr=%s", code, stdout, stderr)
	}

	code, stdout, stderr = runCLI(t, "help", "queue", "create")
	if code != 0 || !strings.HasPrefix(stdout, "Usage: bk queue create ") {
		t.Errorf("help queue create: exit=%d stdout=%.80q stderr=%s", code, stdout, stderr)
	}

	code, _, stderr = runCLI(t, "help", "hosted-queue")
	if code == 0 || !strings.Contains(stderr, `no help topic or command matches "hosted-queue"`) || !strings.Contains(stderr, "hosted-queues") {
		t.Errorf("help hosted-queue: exit=%d stderr=%s", code, stderr)
	}

	// Whole words of a section name select the only section that has them.
	code, stdout, stderr = runCLI(t, "help", "hosted-queues", "pause")
	if code != 0 || !strings.HasPrefix(stdout, "## Pause and resume the queue\n") || strings.Contains(stdout, "## Delete") || !strings.HasSuffix(stdout, "```\n") {
		t.Errorf("help hosted-queues pause: exit=%d stdout=%q stderr=%s", code, stdout, stderr)
	}

	// Part of a word does not select a section: "use" is in "pause".
	code, _, stderr = runCLI(t, "help", "hosted-queues", "use")
	if code == 0 || !strings.Contains(stderr, `has no section "use"`) {
		t.Errorf("help hosted-queues use: exit=%d stderr=%s", code, stderr)
	}

	code, _, stderr = runCLI(t, "help", "hosted-queues", "queue")
	if code == 0 || !strings.Contains(stderr, "matches more than one section") || !strings.Contains(stderr, "delete-the-queue") {
		t.Errorf("help hosted-queues queue: exit=%d stderr=%s", code, stderr)
	}

	// The index lists sections without their bodies.
	code, stdout, stderr = runCLI(t, "help", "-o", "json")
	var index []help.Topic
	if err := json.Unmarshal([]byte(stdout), &index); code != 0 || err != nil {
		t.Fatalf("help -o json: exit=%d err=%v stderr=%s", code, err, stderr)
	}
	i := slices.IndexFunc(index, func(topic help.Topic) bool { return topic.Name == "hosted-queues" })
	if i < 0 || index[i].Body != "" || len(index[i].Sections) == 0 {
		t.Fatalf("help -o json: hosted-queues = %+v", index)
	}
	for _, section := range index[i].Sections {
		if section.Body != "" {
			t.Errorf("help -o json: section %q has a body", section.Name)
		}
	}
	if !slices.ContainsFunc(index[i].Sections, func(s help.Section) bool {
		return s.Name == "pause-and-resume-the-queue" && s.Title == "Pause and resume the queue"
	}) {
		t.Errorf("help -o json: sections = %+v", index[i].Sections)
	}

	code, stdout, stderr = runCLI(t, "help", "hosted-queues", "delete", "--json")
	var section help.Section
	if err := json.Unmarshal([]byte(stdout), &section); code != 0 || err != nil || section.Name != "delete-the-queue" || !strings.Contains(section.Body, "bk queue delete") {
		t.Errorf("help hosted-queues delete --json: exit=%d err=%v stdout=%s stderr=%s", code, err, stdout, stderr)
	}

	code, _, stderr = runCLI(t, "help", "queue", "create", "-o", "json")
	if code == 0 || !strings.Contains(stderr, "works only with help topics") {
		t.Errorf("help queue create -o json: exit=%d stderr=%s", code, stderr)
	}
}
