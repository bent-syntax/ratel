# Ratel

A small programming language. You write one `.ratel` file and get a program for Windows and one for Linux, without changing the code. *Ratel* is Dutch for *rattle*: the style, and the idea of contracts, come from [Rattle](https://github.com/anthropics/rattle), Anthropic's research language. No code of Rattle is used.

```
fn divide(a: int, b: int) -> int
    requires { b != 0 }
    ensures { result * b + a % b == a }
{
    a / b
}

fn main() {
    print("17 / 5 = {divide(17, 5)}")
}
```

## Install

1. Install [Go](https://go.dev/dl), 1.23 or newer (1.25 for some addons). Ratel uses it to make the programs.
2. Get Ratel. Download `ratel.exe` (Windows) or `ratel` (Linux) from [Releases](https://github.com/bent-syntax/ratel/releases), or build it yourself:

```
git clone https://github.com/bent-syntax/ratel
cd ratel
go build -o ratel.exe .          on Linux: go build -o ratel .
```

3. Put that file in a folder that is in your PATH. On Linux also: `chmod +x ratel`. Windows can warn about the downloaded file, because it is not signed.

## Your first program

Make a file `hello.ratel`:

```
fn main() {
    let name = input("What is your name? ") catch { "you" }
    print("Hi {name}!")
}
```

Then `ratel run hello.ratel`. And `ratel build hello.ratel --os all` makes a program for Windows and one for Linux that you can give to others; they need neither Ratel nor Go.

## Start

```
ratel run examples/tour.ratel                build and start
ratel check file.ratel                       only look for mistakes
ratel test file.ratel                        run the tests in the file and look for memory leaks
ratel run --leaks file.ratel                 look for memory leaks while it runs
ratel build file.ratel --os all              a program for Windows and one for Linux
ratel build file.ratel --fast                without requires, ensures and assert (so do nothing in an assert that the program needs)
```

`examples/tour.ratel` shows nearly everything on one page.

## How it differs from Rattle

| | Rattle | Ratel |
|---|---|---|
| Systems | Linux | Windows and Linux |
| Contracts | proven for every input, before the program runs | checked while the program runs; a call with fixed values that breaks `requires` is already refused while building |
| Memory | ownership, no garbage collector | garbage collector |
| Behind it | its own verified compiler | writes Go; Go's compiler makes the program |

A contract in Ratel finds mistakes. It is not a proof.

## The language

**Values.** `let x = 5` never changes. `let mut x = 5` can change. A type is optional: `let x: float = 5`. Types: `int` (64 bits), `float`, `str`, `bool`, `byte`, `any`, `error`, `i8` to `i64`, `u8` to `u64`, `f32`, list `[int]`, map `{str: int}`, function `fn(int) -> str`, reference `&Player`. Numbers do not change type on their own: write `float(n)` or `int(x)`. Dividing two whole numbers gives a whole number. What is in an `any` can only be printed, compared or made into text; read JSON into a struct to calculate with it. A number that gets too big for `int` starts again at the lowest one. A calculation with only written numbers is done while building, without that limit: when its result does not fit, the program is refused.

**Text.** `"Hi {name}, {price:.2}"` puts values in a text, with two decimals for the last one. `\{` is the character itself. Between two `` ` `` a text can have more lines, and `{ }` mean nothing in it. `len(s)` counts bytes; `chars(s)` gives a list of characters. `bytes(s)` gives the `[byte]` that many Go packages want, and `str(b)` makes text of it again; `print` shows a `[byte]` as text too.

**Lines.** The end of the line is the end of the statement, except between `( )` and `[ ]` and after an operator or comma. So put `+`, `&&` and the like at the end of a line, not at the start of the next one. A line that starts with `.name` does belong to the line above. Everything in a line is done from left to right. One exception: when `f` puts a whole new list in `xs`, `xs[0] = f()` writes in that new list.

**Functions.** `fn add(a: int, b: int) -> int { a + b }`. The last line of a block is its value; `return` works too. `fn largest<T: ord>(xs: [T]) -> T` works for several types: `ord` can be compared, `number` can be calculated with, `eq` has `==`, `any` is everything. A function without a name: `fn(x: int) -> int { x * 2 }`. A parameter cannot change, unless it is `mut`; the caller then writes `mut` too, and sees the change: `fn add_one(mut xs: [int])`, `add_one(mut numbers)`.

**References.** `&p` is not a copy but p itself: `let a = &p` and then `a.score = 5` changes p. `&Player{ ... }`, or `&Circle(2.0)` for a variant, makes something that several places can share, such as the next one in a chain: `struct Node { v: int, next: &Node }`. `nil` is a reference to nothing.

**Choices and loops.** `if a { } else if b { } else { }`, `while x < 5 { }`, `for i in 0..10 { }` (0 to 9), `for x in list { }`, `for i, x in list { }`, `for key, value in map { }` (in no fixed order), `for key in keys(map) { }` (sorted), `for c in chars(text) { }`, `break`, `continue`. `if` and `match` can give a value: `let word: str = if n == 1 { "one" } else { "more" }` (the type is needed there).

**struct, enum, match.**

```
struct Player { name: str, score: int }
enum Shape { Circle(r: float), Rect(w: float, h: float), Dot }

impl Player {
    fn title(self) -> str { "{self.name}!" }
    fn win(mut self, points: int) { self.score += points }     // changes the player
}

let p = Player{name: "An", score: 0}       // every field is needed
match shape {                              // forgetting a variant is a mistake
    Circle(r) => print(r),
    Rect(_, h) => print(h),
    Dot => print("dot"),
}
```

Something with `{ }` in the head of an `if`, `while`, `for` or `match` needs `( )` around it: `if p == (Player{name: "An", score: 0}) { }`. `==` does not work for lists, maps and what has them inside; use `equal(a, b)`.

`match` also works on numbers and texts: `1 | 2 => ...`, and `_ => ...` for everything else. A `trait` names functions that a type must have: `trait Named { fn title(self) -> str }`; every type with those functions fits. When one of them has `mut self`, a reference fits: `let mut n: Named = &p`.

**When something can fail.** A `!` behind the result says so: `fn age(s: str) -> int!`, or `-> !` without a value. `fail "message"` stops with an error. The caller must do something with it:

```
let n = age(text)?                         // pass the error on
let n = age(text) catch err { 0 }          // another value, or return, continue, exit(1)
let n, err = age(text)                     // both; err is nil when it went well
save(n) catch { }                          // on purpose: go on, whatever happens
```

This is also so for the functions of Go packages.

**Contracts.** `requires { }` is what the caller must take care of. `ensures { }` is what the function promises; `result` is its value and `old(x)` is what x was at the start. One condition per clause, as many clauses as you like. A condition only looks, it cannot change anything. `old(x)` copies lists and maps, but not what is behind a reference. `assert x > 0` does the same in the middle of a function. When one is broken the program stops and shows the values and the lines.

**All processors at once.** `parallel for i in 0..n { out[i] = work(i) }`. The body can only change its own variables and separate places in a list. Three things are not checked: a function that you call in it and that changes a `let mut` outside every function, or a function in a field or list that changes something outside the loop; a second name for the same list or map; and two turns that calculate the same place, such as `out[i % 2]`.

**Tests.** `test "name" { assert add(1, 2) == 3 }` next to the code.

**Memory leaks.** You never free memory yourself: what nothing uses any more goes away. One kind of leak is left, memory that can still be reached and keeps growing, such as a list outside every function that only gets longer. There are two checks:

- `ratel test` does every test once, and then does each test that passed many times more. When a line keeps more memory every time, the test fails with `LEAK`, the line and how much. Work in the background that has not ended after 2 seconds is found in the same way. A cache that fills up and then stops growing is no leak.
- `ratel run --leaks file.ratel` measures a program while it runs, and tells at the end (also after Ctrl+C) which lines were still growing. It needs a run of about a second or more. A program in which everything waits for ever, which `ratel run` tells at once, just stays silent here.

A test is not repeated, and says so, when it takes longer than 5 milliseconds, or when it reaches outside the program: `write_file`, `run`, `input`, `http_get`, and the packages `os`, `net` and `database`. `ratel test --leaks` repeats those too. A fast test is done about 2000 times, a slow one about 200 times. So a leak of a few bytes in a slow test can be missed, and a cache that needs thousands of turns to fill can look like a leak.

**More files.** `use "./tools.ratel"` adds everything in that file.

**Work in the background.** `use "time"` and then `time.afterFunc(0, fn() { ... })` starts something beside the rest of the program. Two places that use the same variable at once need a lock: `use "sync"`, `let mut lock = sync.Mutex{}`, `lock.lock()`, `lock.unlock()`. The program ends when `main` ends.

**Everything in Go.** `use "strings"` gives any package that comes with Go, with small letters if you like: `strings.toUpper(s)`, `math.sqrt(2.0)`, `use "net/http"` for a web server. A crash in one request (a function with an `http.ResponseWriter`) is shown and ends that request; the server goes on. A list behind a function that takes any number of values: `f(words...)`. See [pkg.go.dev/std](https://pkg.go.dev/std).

**Addons.** `use "camera"` works like any other package, but these come with Ratel instead of with Go. Everything they do stays on this computer. Some need a model, which you get once:

```
ratel get                 which addons there are, and which are here
ratel get speech          download one, with a check that the file is the right one. --os linux for another system
ratel get --small whisper   without its two large models: for a computer without an NVIDIA card
```

| | |
|---|---|
| `speech` | Speech to text, Dutch, English and 23 other languages, on the processor. Good at sentences; a single short word often comes out wrong: `speech.load()?`, `ear.text(sound)?`, `ear.listen(m, 60)?`. Needs `ratel get speech` |
| `voice` | Reads text aloud with a [Piper](https://github.com/OHF-Voice/piper1-gpl) voice that you have as a file: `voice.open("nl.onnx")?`, `v.make(text)?`. Needs `ratel get voice`. It uses espeak-ng, which is GPL-3: a program with this addon that you give to others has to follow that licence |
| `whisper` | Speech to text on an NVIDIA card (on the processor it works, but takes half a minute a sentence): the engine under a program that wants to choose between guesses itself. For everything else take `speech`. Needs `ratel get whisper`, 2 GB to download |
| `wake` | Waits for words you choose: `wake.load("hey nova", "stop")?`, `ear.wait(m)?`. Free words are heard about half to three quarters of the time; a trained file, `wake.load("wake.bin")?`, is much better. Needs `ratel get wake` |
| `face` | Finds and recognizes faces: `face.find(p)?`, `face.open("people.json")?`, `book.learn(name, p)?`, `book.who(p, f)?`. A photo of somebody is that person too, so it is no lock. Needs `ratel get face` |
| `camera` | `camera.open("")?` (or a name, a file, an address), `cam.next()?`, `camera.load(file)?`, `p.save(file)?`, `p.size(w, h)`, `p.cut(x, y, w, h)`, `p.mirror()`, `p.turn(1)` |
| `mic` | `mic.open("")?`, `m.next()?`, `mic.load(file)?`, `mic.save(file, sound)?`, `mic.loud(sound)` |
| `regex` | Patterns with everything the package `regexp` leaves out, such as `(?=...)` and `(?<!...)`: `new` `has` `is` `first` `all` `sub` `swap` `split` |
| `task` | Work in the background: `task.start(f)`, `task.try(f)` (a crash becomes an error), `task.newQueue(list)`, `task.newFlag()` |
| `json` | JSON without a struct: `json.parse(text)?`, `v.at("name").str()`, `json.object().set("a", 1).text()` |
| `model` | Runs any ONNX model: `model.open(file, 2)?`, `m.run(model.floats(xs, 1, 80))?`. Needs `ratel get model` |
| `dll` | Calls functions in a library of the system: `dll.of("user32.dll").call("MessageBeep", 0)`. A wrong number here can crash the program without a message |

Camera and microphone need the program ffmpeg 5.1 or newer: `winget install Gyan.FFmpeg`, or `sudo apt install ffmpeg`. A program that uses `speech`, `wake`, `face`, `model` or `dll` needs Go 1.25 or newer to build. `examples/` has a small program for the camera, a face, a wake word and speech.

A type of a package that itself has a type: `&task.Queue<str>`.

### Built in

| | |
|---|---|
| Lists | `len` `push(xs, x)` `pop(xs)` `copy` `contains` `sort(xs)` `sort_by(people, fn(p: Person) -> int { p.age })` `map(xs, f)` `filter(xs, f)` `sum` `equal(a, b)` |
| Maps | `get(m, key, other)` `has(m, key)` `keys(m)` (sorted) `delete(m, key)` `copy` `len` |
| Numbers | `min` `max` `abs` `random(n)` `int` `float` `parse_int(s)` ! `parse_float(s)` ! |
| Text | `str(x)` `chars(s)` `bytes(s)` `to_json(x)` ! `from_json(text, &x)` ! |
| Outside | `print` `input(question)` ! `read_file` ! `write_file(name, text)` ! `list_dir` ! `exists` `run(program, word, word)` or `run(program, words...)` ! `http_get(url)` ! `args()` `env(name)` `os_name()` `now()` `sleep(seconds)` `exit(code)` |

! can fail. `sort`, `sort_by`, `map` and `filter` give a new list. An enum in JSON is `"Dot"` or `{"Circle": {"r": 2.5}}`. `ratel run` shows a crash as one line and the places in your source.

Lists and maps are shared: after `let b = a`, `b[0] = 1` changes a too. After a `push` to one of the two names of a list they can be different lists, so make a real second list with `copy(a)`. That also copies the lists and maps inside it, but not what is behind a reference. `m[key]` gives 0, "" or an empty value when the key is not there.

## What it cannot do (yet)

- Prove a contract, as Rattle does.
- Types with type names in them (`struct Stack<T>`).
- Change something in a map directly when it is a struct: `let mut p = m[key]`, `p.score = 1`, `m[key] = p`.
- Packages from the internet; only what comes with Go, and the addons.
- Macs and ARM computers. Go can do it, `--os` just does not offer it.
- Make a program for Windows do something on Linux that Linux does not have, such as moving the windows of other programs. Ask `os_name()` and do it differently there.

## How it works

`lex.go` splits the text in words, `parse.go` makes a tree of it (`ast.go`), `emit.go` writes Go, with the line of the Ratel source at every statement, and `main.go` lets Go build that. Go checks the types; `translate` turns its messages into Ratel words. `rt/` goes into every program; `rt/leak` only into those of `ratel test` and `ratel run --leaks`. It starts Go's compiler and linker directly, which is about three times faster than `go build`; `forgotten` finds what only Go's type checker can see, such as errors of Go functions that nobody looks at. The Go project of each program is in the cache folder (`%LocalAppData%\ratel`, `~/.cache/ratel`), which you can delete.

`go test .` runs the tests of Ratel itself: the programs in `testdata`, with what must come out.

## Licence

[MIT](LICENSE): do with it what you like, also with the programs that you make. Three parts have a licence of their own, in their folder:

- `addon/voice` is GPL-3.0, because it follows espeak-ng. It only counts for programs with `use "voice"`.
- `addon/purego` is Apache-2.0, from [purego](https://github.com/ebitengine/purego).
- `addon/regex/engine` is MIT, from [regexp2](https://github.com/dlclark/regexp2).

The models of `ratel get` come from their own makers, each with its own licence.
