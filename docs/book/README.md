# One Prompt, Two Languages

*A gentle introduction to grsh*

grsh is a shell in which commands look like commands and logic is written in
Go. This book explains why such a thing is worth having, and then teaches you
to use it, starting from `ls` and ending with a complete program.

## Who this is for

You have used a terminal, and you have written, or at least repaired, a shell
script. That is all you need. You do not need to know Go: the parts grsh uses
are introduced as they come up. If you already write Go, you will move quickly
through chapters 5 and 11, and everything else will still be new.

## How to read it

The chapters build on each other, and each one adds only a few ideas. From
chapter 3 on there is a practice directory to work in, so you can type every
example yourself. Please do. A shell is learned with the fingers.

Most chapters end with a few exercises. The answers are folded away beneath
them.

## Contents

**Part One: Why**

1. [The script that grew](01-the-script-that-grew.md)
2. [Two languages in one file](02-two-languages-in-one-file.md)

**Part Two: First steps**

3. [Getting started](03-getting-started.md)
4. [It is just a shell](04-it-is-just-a-shell.md)
5. [A little Go](05-a-little-go.md)
6. [Which language is this line?](06-which-language-is-this-line.md)

**Part Three: The bridge**

7. [From commands to Go](07-from-commands-to-go.md)
8. [From Go to commands](08-from-go-to-commands.md)
9. [When things go wrong](09-when-things-go-wrong.md)

**Part Four: Writing programs**

10. [Your first script](10-your-first-script.md)
11. [Giving data a shape](11-giving-data-a-shape.md)
12. [The toolbox](12-the-toolbox.md)
13. [Leaving bash behind](13-leaving-bash-behind.md)

**Part Five: Day to day**

14. [Living at the prompt](14-living-at-the-prompt.md)
15. [Several things at once](15-several-things-at-once.md)

**Part Six: Going further**

16. [A complete program](16-a-complete-program.md)
17. [How grsh works](17-how-grsh-works.md)
18. [Where the edges are](18-where-the-edges-are.md)

[Appendix: the cheat sheet](appendix-cheat-sheet.md)

## Conventions

A line starting with `grsh ~/grsh-book>` was typed at grsh's own prompt. A
line starting with `$` can be typed at any shell's prompt, grsh's included.
Lines without a prompt are output, or the contents of a script. Short scripts
were run from a file called `example.grsh`, so that is the name you will see
in their error messages.

```
grsh ~/grsh-book> echo hello
hello
```

The output in this book was produced by running the examples with grsh
0.2.0-dev on macOS. On Linux the external commands format some things
differently. `wc` pads its numbers less, `ls` sets its columns closer and words
its errors another way, and a job suspended with Ctrl+Z leaves the status 148
where macOS has 146. The lines that are grsh's own are the same on both.

grsh is alpha software and its language may still change. When the book and
the [language reference](../LANGUAGE.md) disagree, believe the program first,
the reference second and the book third.
