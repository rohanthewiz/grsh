# 14. Living at the prompt

Scripts are half the story. A shell is also a place you spend your day, and
grsh takes some trouble to make it a pleasant one. Little in this chapter is
essential, and all of it is nice to have.

## Help while you type

The line under your input is there to help.

Start a call to a library function, and it shows what the function takes and
what it returns:

```
grsh ~/grsh-book> strings.Split(
strings.Split(string, string) []string
```

Start a block, and it shows what you are inside of, which is a comfort when
you are three levels down:

```
grsh ~/grsh-book> func greet(who string) {
              ...   for i := range 3 {
              ...     echo hi
… func greet ▸ for
```

Type an alias, and it shows what the alias stands for.

Colours help too. The name of a command is green if there is such a command
and red if there isn't, so you can often see a typing mistake before you
press Enter. `?name` is coloured the same way: green if the variable exists,
red if it doesn't.

## Typing less

**Tab** completes commands, filenames, your own variables and functions, and
the contents of packages: `fmt.Pr` and Tab offers `Println` and its siblings.

**Suggestions** appear in grey after the cursor when you begin something you
have typed before. Press → to accept one, or keep typing to ignore it.

**↑** brings back earlier lines, and **Ctrl+R** searches them. `history` lists
what you have entered in this session. A whole function counts as one entry.

## Editing the line

The keys you know from bash work here too.

| Key | Does |
|---|---|
| Home, End, or Ctrl+A, Ctrl+E | go to the start or the end of the line |
| Alt+B, Alt+F | go back or forward a word |
| Ctrl+W | cut the word before the cursor |
| Ctrl+U, Ctrl+K | cut everything before the cursor, or after it |
| Ctrl+Y | put back what you cut |
| Ctrl+_ | undo |
| Ctrl+X Ctrl+E | open what you are typing in your `$EDITOR` |

If your fingers know vi better, put this in `~/.inputrc`:

```
set editing-mode vi
```

From the next time you start grsh, each line begins in insert mode, and Esc
takes you to command mode. The cursor tells you which one you are in: a bar
for insert, a block for command.

`~/.inputrc` is not grsh's own file. Bash reads it too, along with other
programs that edit lines the same way. To change grsh and leave the rest
alone, say so:

```
$if grsh
set editing-mode vi
$endif
```

## Looking at things

You have used `?name` since chapter 5. It is most useful on larger values,
which it lays out properly.

```console
grsh ~/grsh-book> type Service struct { Name string; Port int }
grsh ~/grsh-book> api := Service{"api", 8080}
grsh ~/grsh-book> ?api
api: Service {
  Name  "api"
  Port  8080
}
grsh ~/grsh-book> ports := map[string]int{"api": 8080, "web": 3000}
grsh ~/grsh-book> ?ports
ports: map[string]int (len 2) {
  "api": 8080
  "web": 3000
}
```

`type` with a single name says what that name would run.

```console
grsh ~/grsh-book> type echo
echo is a shell builtin
grsh ~/grsh-book> type grep
grep is /usr/bin/grep
```

## Stopping things

**Ctrl+C** stops whatever is running, and it means all of it. If a loop is
busy starting one command after another, one press ends the loop and not
merely the current command.

```
grsh ~/grsh-book> for i := range 100 {
              ...   echo turn {i}
              ...   sleep 5
              ... }
turn 0
grsh ~/grsh-book [130]>
```

Ctrl+C was pressed during the first `sleep`, and there was no turn 1. The
status 130 means *interrupted*.

At the prompt, Ctrl+C throws away the line you are typing. **Ctrl+D** on an
empty line leaves the shell.

## Your own startup file

When the prompt starts, grsh first runs `~/.grshrc`, if you have one. It is
an ordinary grsh script, so it can hold both languages:

```
# ~/.grshrc

alias ll='ls -l'
export EDITOR=vim

// Make a directory and go there.
func mkcd(dir string) {
    mkdir -p {dir}
    cd {dir}
}
```

Now `ll` works, and so does `mkcd("some/new/place")`. The function can do what
no separate script could, which is to change the directory *you* are in,
because it runs inside your shell.

If you come from zsh, `grsh init` writes a first version from your `.zshrc`.
It carries over what it is sure about, such as aliases, exports and changes to
`PATH`. The rest it keeps as comments, with a note where something is worth
moving by hand. If you already have a `~/.grshrc`, it leaves that alone and
writes `~/.grshrc.new`.

To start without the file, use `grsh -norc`.

## Your own prompt

The prompt is a template in `GRSH_PROMPT`.

```
export GRSH_PROMPT='{cyan}%d{reset} %g%s> '
```

| Code | Shows |
|---|---|
| `%d` | the directory |
| `%g` | the git branch |
| `%s` | the last exit status, if it wasn't 0 |
| `%j` | the number of background jobs, if any |
| `%t` | the time |
| `{red}`, `{cyan}`, `{bold}` … `{reset}` | colours |

Use single quotes, so that grsh leaves the braces alone. Put the line in your
`.grshrc` to keep it.

## Keeping what you did

Working something out at the prompt often leaves you with a script you have
already written. `session save` puts it in a file, as you saw in chapter 10.
With a number it takes the last so many entries, and without one it takes the
whole session.

```console
grsh ~/grsh-book> todos := lines($(grep -h TODO notes/tuesday.md notes/wednesday.md))
grsh ~/grsh-book> printf '%s\n' {todos} | sort
- TODO book the train
- TODO call the bank
- TODO write the tests
grsh ~/grsh-book> session save 2 todos.grsh
saved 2 unit(s) to todos.grsh
```

What was true in chapter 2 is worth repeating here: what you type is what you
save. Nothing had to be translated.

---

Previous: [Leaving bash behind](13-leaving-bash-behind.md) ·
Next: [Several things at once](15-several-things-at-once.md)
