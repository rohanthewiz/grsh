# 5. A little Go

The other half of grsh is Go. This chapter teaches enough of it to be useful,
and assumes you have never seen any. If you have, skim it for the grsh
habits: `?name`, `iff`, and what a bare name does.

## Values and names

`:=` makes a variable and gives it a value.

```console
grsh ~/grsh-book> city := "Oslo"
grsh ~/grsh-book> temperature := -4
grsh ~/grsh-book> fmt.Println("It is", temperature, "degrees in", city)
It is -4 degrees in Oslo
```

`fmt.Println` prints whatever you give it, with spaces between. The name
comes from Go: `fmt` is a package, a named collection of functions, and
`Println` is one of the functions in it.

Once a variable exists, a plain `=` changes it.

```console
grsh ~/grsh-book> temperature = 2
grsh ~/grsh-book> fmt.Println(temperature + 10)
12
```

So `:=` is for the first time, and `=` for every time after that.

You might expect to see a variable by typing its name. But a word on its own
is a command, so grsh goes looking for a program called `city`. To look at a
variable, put a question mark in front.

```console
grsh ~/grsh-book> city
grsh: city: command not found
grsh ~/grsh-book [127]> ?city
city: string (len 4) = "Oslo"
```

`?` works only at the prompt. It shows you the value and what kind of value
it is. (It isn't a command, so the `[127]` left by the line before it is still
showing.)

## Kinds of value

Go keeps text and numbers apart. This is the largest difference from bash,
where everything is text.

```console
grsh ~/grsh-book [127]> count := 17
grsh ~/grsh-book> count = "seventeen"
grsh: cannot use seventeen (string) as int
    count = "seventeen"
    ^
```

`count` began as an `int`, a whole number, and grsh will not let it quietly
become something else. The `^` points at the part it objects to. The kinds
you will meet most are these:

| Type | For | Example |
|---|---|---|
| `string` | text | `"Oslo"` |
| `int` | whole numbers | `17` |
| `float64` | numbers with a fraction | `14.2` |
| `bool` | yes or no | `true` |

Dividing one `int` by another gives an `int`, as in bash. When you want the
fraction, convert first.

```console
grsh ~/grsh-book [1]> fmt.Println(17 / 120)
0
grsh ~/grsh-book> fmt.Println(float64(17) / 120)
0.14166666666666666
```

`fmt.Printf` gives you control over how things look. `%d` stands for a whole
number, `%s` for text, `%.1f` for a number with one decimal place, `%%` for a
percent sign, and `\n` for the end of the line.

```console
grsh ~/grsh-book> fmt.Printf("%d of %d is %.1f%%\n", 17, 120, 100 * float64(17) / 120)
17 of 120 is 14.2%
```

There is the 14.2 that bash wouldn't give us.

## Text

Strings join with `+`, and the `strings` package has the usual tools.

```console
grsh ~/grsh-book> fmt.Println("Hello, " + city)
Hello, Oslo
grsh ~/grsh-book> fmt.Println(strings.ToUpper(city))
OSLO
grsh ~/grsh-book> fmt.Println(strings.Contains(city, "slo"))
true
grsh ~/grsh-book> fmt.Println(strings.ReplaceAll("a-b-c", "-", "+"))
a+b+c
```

## Choosing

`if` takes a condition and a block in braces. The braces are required, and
there are no parentheses around the condition.

```console
grsh ~/grsh-book> if temperature < 0 {
              ...   fmt.Println("freezing")
              ... } else {
              ...   fmt.Println("not so bad")
              ... }
not so bad
```

You don't type the indentation. grsh adds it for you as you go.

The comparisons are `==`, `!=`, `<`, `<=`, `>` and `>=`. You join them with
`&&` for *and*, `||` for *or*, and put `!` in front for *not*.

When you are choosing between two values, `iff` does it in one line. It is
grsh's own addition, because Go has nothing for the purpose.

```console
grsh ~/grsh-book> fmt.Println(iff(temperature < 0, "freezing", "not so bad"))
not so bad
```

## Repeating

Go has one kind of loop, `for`, with several shapes. The one you'll use most
walks through a list.

```console
grsh ~/grsh-book> cities := []string{"Oslo", "Lima", "Cairo"}
grsh ~/grsh-book> for _, c := range cities {
              ...   fmt.Println("Hello,", c)
              ... }
Hello, Oslo
Hello, Lima
Hello, Cairo
```

`[]string` means *a list of strings*. Go calls such a list a **slice**.

`range` hands you two things on each turn: the position, counting from 0, and
the item. Here we didn't want the position, and `_` is how you say so.

To repeat a fixed number of times, `range` over a number.

```console
grsh ~/grsh-book> for i := range 3 {
              ...   fmt.Println("turn", i)
              ... }
turn 0
turn 1
turn 2
```

`for` with only a condition carries on for as long as it is true. `break`
leaves any loop early, and `continue` skips to the next turn.

```console
grsh ~/grsh-book> n := 1
grsh ~/grsh-book> for n < 100 {
              ...   n = n * 3
              ... }
grsh ~/grsh-book> fmt.Println(n)
243
```

## Functions

A function has a name, a list of inputs with their types, and the type of
what it gives back.

```console
grsh ~/grsh-book> func percent(part int, whole int) float64 {
              ...   return 100 * float64(part) / float64(whole)
              ... }
grsh ~/grsh-book> fmt.Println(percent(17, 120))
14.166666666666666
```

Everything you define stays for the rest of the session: variables, functions
and all.

Now for the best part. Commands work inside all of this. Give each one a line
to itself, and a Go block can hold as many as you like.

```console
grsh ~/grsh-book> for i := range 3 {
              ...   echo "knock"
              ... }
knock
knock
knock
grsh ~/grsh-book> echo "who's there?"
who's there?
```

## Try it

1. Make a variable holding the number of days in a leap year, and print how
   many hours that is.
2. Print the numbers from 1 to 5, each with its square.
3. Write a function `shout` that takes a string and returns it in capitals
   with an exclamation mark on the end.

<details>
<summary>Answers</summary>

```console
grsh ~/grsh-book> days := 366
grsh ~/grsh-book> fmt.Println(days * 24)
8784
grsh ~/grsh-book> for i := range 5 {
              ...   fmt.Println(i+1, (i+1)*(i+1))
              ... }
1 1
2 4
3 9
4 16
5 25
grsh ~/grsh-book> func shout(s string) string {
              ...   return strings.ToUpper(s) + "!"
              ... }
grsh ~/grsh-book> fmt.Println(shout("hello"))
HELLO!
```

`range 5` counts from 0 to 4, so the loop adds 1.

</details>

---

Previous: [It is just a shell](04-it-is-just-a-shell.md) ·
Next: [Which language is this line?](06-which-language-is-this-line.md)
