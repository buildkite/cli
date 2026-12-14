// Package help shows long-form help topics with "bk help <topic>".
//
// A topic is a Markdown guide in the topics directory. Its file name is the
// topic name and its first heading is the summary shown in topic lists. Each
// "## " heading starts a section that "bk help <topic> <section>" shows alone.
package help

import (
	"embed"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"unicode"

	"github.com/alecthomas/kong"
	"github.com/buildkite/cli/v3/internal/cli"
	"github.com/buildkite/cli/v3/internal/config"
	bkIO "github.com/buildkite/cli/v3/internal/io"
	"github.com/buildkite/cli/v3/pkg/output"
)

//go:embed topics/*.md
var files embed.FS

type Topic struct {
	Name     string    `json:"name" yaml:"name"`
	Summary  string    `json:"summary" yaml:"summary"`
	Sections []Section `json:"sections" yaml:"sections"`
	Body     string    `json:"body,omitempty" yaml:"body,omitempty"`
}

// Section is the part of a topic from one "## " heading to the next.
type Section struct {
	Name  string `json:"name" yaml:"name"`
	Title string `json:"title" yaml:"title"`
	Body  string `json:"body,omitempty" yaml:"body,omitempty"`
}

// Topics returns all help topics, sorted by name.
func Topics() []Topic {
	entries, err := files.ReadDir("topics")
	if err != nil {
		panic(err) // The topics directory is embedded at build time.
	}
	topics := make([]Topic, 0, len(entries))
	for _, entry := range entries {
		body, err := files.ReadFile(path.Join("topics", entry.Name()))
		if err != nil {
			panic(err)
		}
		heading, _, _ := strings.Cut(string(body), "\n")
		topics = append(topics, Topic{
			Name:     strings.TrimSuffix(entry.Name(), ".md"),
			Summary:  strings.TrimPrefix(heading, "# "),
			Sections: sections(string(body)),
			Body:     string(body),
		})
	}
	return topics
}

func sections(body string) []Section {
	result := []Section{}
	inFence := false
	for _, line := range strings.SplitAfter(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
		}
		if title, ok := strings.CutPrefix(line, "## "); ok && !inFence {
			title = strings.TrimSpace(title)
			result = append(result, Section{Name: sectionName(title), Title: title})
		}
		if len(result) > 0 {
			result[len(result)-1].Body += line
		}
	}
	for i := range result {
		result[i].Body = strings.TrimRight(result[i].Body, "\n") + "\n"
	}
	return result
}

// sectionName turns a heading such as "Pause and resume the queue" into
// "pause-and-resume-the-queue".
func sectionName(title string) string {
	var b strings.Builder
	separate := false
	for _, r := range strings.ToLower(title) {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			separate = true
			continue
		}
		if separate && b.Len() > 0 {
			b.WriteByte('-')
		}
		b.WriteRune(r)
		separate = false
	}
	return b.String()
}

// Section returns the section with the given name, or else the only section
// whose name contains it as whole words, such as "pause" or "queue-uuid".
func (t Topic) Section(name string) (Section, error) {
	var matches []Section
	for _, section := range t.Sections {
		if section.Name == name {
			return section, nil
		}
		if strings.Contains("-"+section.Name+"-", "-"+name+"-") {
			matches = append(matches, section)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return Section{}, fmt.Errorf("topic %q has no section %q\n\n%s", t.Name, name, sectionList(t.Sections))
	default:
		return Section{}, fmt.Errorf("%q matches more than one section of topic %q\n\n%s", name, t.Name, sectionList(matches))
	}
}

func sectionList(sections []Section) string {
	var b strings.Builder
	b.WriteString("Sections:\n")
	for _, section := range sections {
		fmt.Fprintf(&b, "  %s\n", section.Name)
	}
	return b.String()
}

// outline returns the topic without the body of each section.
func (t Topic) outline() Topic {
	t.Sections = slices.Clone(t.Sections)
	for i := range t.Sections {
		t.Sections[i].Body = ""
	}
	return t
}

// TopicList returns help text that lists the available topics.
func TopicList() string {
	var b strings.Builder
	b.WriteString("Help topics:\n")
	for _, topic := range Topics() {
		fmt.Fprintf(&b, "  %-16s %s\n", topic.Name, topic.Summary)
	}
	b.WriteString("\nRun \"bk help <topic>\" to read a topic, or \"bk help <topic> <section>\" to read\none section. Run \"bk help -o json\" to list the topics and their sections.\n")
	return b.String()
}

type HelpCmd struct {
	Args []string `arg:"" optional:"" name:"topic" help:"Help topic and section, or a command to show its help"`
	output.OutputFlags
}

func (c *HelpCmd) Help() string {
	return TopicList() + `
Run "bk help <command>" to show the same help as "bk <command> --help". When a
topic has the name of a command, "bk help <command>" shows the topic. Run
"bk <command> --help" to show the flags of the command.

A section name is the heading of the section in lowercase, with hyphens
between words. One or more whole words of a name are enough when they match
only one section.

Examples:
  # Read the guide to hosted queues
  $ bk help hosted-queues

  # Read only the section about pausing a queue
  $ bk help hosted-queues pause

  # List all topics and their sections as JSON
  $ bk help -o json

  # Show help for a command
  $ bk help queue create
`
}

func (c *HelpCmd) Run(kctx *kong.Context, globals cli.GlobalFlags) error {
	// Help ignores the configured output format, because help is for reading.
	format := output.Format(c.Output)
	structured := format != "" && format != output.FormatText

	if len(c.Args) == 0 && structured {
		index := Topics()
		for i := range index {
			index[i] = index[i].outline()
			index[i].Body = ""
		}
		return output.Write(os.Stdout, index, format)
	}
	if len(c.Args) > 0 {
		for _, topic := range Topics() {
			if topic.Name == c.Args[0] {
				// A topic can have the name of a command, such as auth. Then
				// a subcommand comes before a part of a section name, so
				// "bk help auth login" shows the help of the login command.
				// Only a subcommand counts, not a positional argument such
				// as the endpoint of "bk api errors". A full section name
				// always shows the section.
				exact := len(c.Args) == 2 && slices.ContainsFunc(topic.Sections, func(s Section) bool { return s.Name == c.Args[1] })
				if len(c.Args) > 1 && !exact {
					if traced, err := kong.Trace(kctx.Kong, c.Args); err == nil && traced.Error == nil && traced.Selected() != nil && traced.Selected().Depth() > 0 {
						if structured {
							return fmt.Errorf("--output %s works only with help topics", format)
						}
						return traced.PrintUsage(false)
					}
				}
				return showTopic(topic, c.Args[1:], format, globals)
			}
		}
	}
	if structured {
		return fmt.Errorf("--output %s works only with help topics", format)
	}

	traced, err := kong.Trace(kctx.Kong, c.Args)
	if err == nil {
		err = traced.Error
	}
	if err != nil {
		return fmt.Errorf("no help topic or command matches %q\n\n%s", strings.Join(c.Args, " "), TopicList())
	}
	if len(c.Args) > 0 {
		return traced.PrintUsage(false)
	}
	if err := traced.PrintUsage(false); err != nil {
		return err
	}
	// The root help does not list the topics while the help command is
	// hidden, so "bk help" lists them after it.
	_, err = fmt.Fprint(kctx.Stdout, "\n"+TopicList())
	return err
}

func showTopic(topic Topic, args []string, format output.Format, globals cli.GlobalFlags) error {
	var value any
	var text string
	switch len(args) {
	case 0:
		value, text = topic.outline(), topic.Body
	case 1:
		section, err := topic.Section(args[0])
		if err != nil {
			return err
		}
		value, text = section, section.Body
	default:
		return fmt.Errorf("too many arguments: use bk help %s [<section>]", topic.Name)
	}

	if format != "" && format != output.FormatText {
		return output.Write(os.Stdout, value, format)
	}
	conf := config.New(nil, nil)
	writer, cleanup := bkIO.Pager(globals.DisablePager() || conf.PagerDisabled(), conf.Pager())
	defer func() { _ = cleanup() }()
	_, err := fmt.Fprint(writer, text)
	return err
}
