package main

type Type struct {
	Kind   string // name, list, map, fn, ref
	Name   string
	A, B   *Type   // list: A; map: A to B; ref: A; fn: B is the result
	Params []*Type // fn
	Fails  bool    // T! : the function can fail
	Pos    Pos
}

type Param struct {
	Name string
	Type *Type
	Mut  bool
	Pos  Pos
}

type Clause struct {
	Cond Expr
	Text string
	Pos  Pos
}

type Fn struct {
	Name     string
	Generics [][2]string // name, constraint
	Params   []Param
	Ret      *Type // nil: nothing
	Requires []Clause
	Ensures  []Clause
	Body     *Block
	Pos      Pos
	Recv     string // type of the impl block
	Self     bool
	MutSelf  bool
}

type Struct struct {
	Name   string
	Fields []Param
	Pos    Pos
}

type Variant struct {
	Name   string
	Fields []Param
	Enum   *Enum
	Pos    Pos
}

type Enum struct {
	Name     string
	Variants []*Variant
	Pos      Pos
}

type Trait struct {
	Name    string
	Methods []*Fn
	Pos     Pos
}

type Test struct {
	Name string
	Body *Block
	Pos  Pos
}

type Use struct {
	Path string
	Pos  Pos
}

type Program struct {
	Uses    []Use
	Fns     []*Fn
	Structs []*Struct
	Enums   []*Enum
	Traits  []*Trait
	Lets    []*Let
	Tests   []*Test
}

type Block struct {
	Stmts []Stmt
	End   Pos
}

type Stmt interface{ At() Pos }
type Expr interface{ At() Pos }

func (p Pos) At() Pos { return p }

type (
	Let struct {
		Pos
		Names []string
		Mut   bool
		Type  *Type
		Val   Expr
	}
	Assign struct {
		Pos
		To  Expr
		Op  string
		Val Expr
	}
	ExprStmt struct {
		Pos
		X Expr
	}
	Return struct {
		Pos
		X Expr
	}
	Break    struct{ Pos }
	Continue struct{ Pos }
	While    struct {
		Pos
		Cond Expr
		Body *Block
	}
	For struct {
		Pos
		Index, Name string
		Over, To    Expr // To: a range Over..To
		Body        *Block
		Parallel    bool
	}
	Fail struct {
		Pos
		X Expr
	}
	Assert struct {
		Pos
		X    Expr
		Text string
	}
	Inner struct {
		Pos
		Body *Block
	}
)

type (
	Lit struct {
		Pos
		Kind Kind // INT, FLOAT, STR; KEYWORD for true, false, nil
		Text string
	}
	Interp struct {
		Pos
		Parts  []Expr
		Digits []string
	}
	Ident struct {
		Pos
		Name string
	}
	Unary struct {
		Pos
		Op string
		X  Expr
	}
	Binary struct {
		Pos
		Op   string
		L, R Expr
	}
	Call struct {
		Pos
		Fn     Expr
		Args   []Expr
		Spread bool // f(xs...)
	}
	MutArg struct {
		Pos
		X Expr
	}
	Index struct {
		Pos
		X, I Expr
	}
	Slice struct {
		Pos
		X, Lo, Hi Expr
	}
	Field struct {
		Pos
		X    Expr
		Name string
	}
	List struct {
		Pos
		Items []Expr
	}
	Map struct {
		Pos
		Keys, Vals []Expr
	}
	StructLit struct {
		Pos
		Type  *Type
		Names []string
		Vals  []Expr
	}
	Try struct {
		Pos
		X Expr
	}
	Catch struct {
		Pos
		X    Expr
		Name string
		Body *Block
	}
	If struct {
		Pos
		Cond Expr
		Then *Block
		Else *Block
	}
	Match struct {
		Pos
		X    Expr
		Arms []Arm
	}
	Lambda struct {
		Pos
		Fn *Fn
	}
)

type Arm struct {
	Pos  Pos
	Pats []Expr // Ident, Call with Ident arguments, or a literal; empty: _
	Body *Block
}

// parts gives the statements, expressions and blocks directly in n.
func parts(n any) (out []any) {
	ex := func(es ...Expr) {
		for _, e := range es {
			if e != nil {
				out = append(out, e)
			}
		}
	}
	bl := func(bs ...*Block) {
		for _, b := range bs {
			if b != nil {
				out = append(out, b)
			}
		}
	}
	switch n := n.(type) {
	case *Block:
		for _, s := range n.Stmts {
			out = append(out, s)
		}
	case *Let:
		ex(n.Val)
	case *Assign:
		ex(n.To, n.Val)
	case *ExprStmt:
		ex(n.X)
	case *Return:
		ex(n.X)
	case *Fail:
		ex(n.X)
	case *Assert:
		ex(n.X)
	case *Inner:
		bl(n.Body)
	case *While:
		ex(n.Cond)
		bl(n.Body)
	case *For:
		ex(n.Over, n.To)
		bl(n.Body)
	case *Interp:
		ex(n.Parts...)
	case *Unary:
		ex(n.X)
	case *Binary:
		ex(n.L, n.R)
	case *Call:
		ex(n.Fn)
		ex(n.Args...)
	case *MutArg:
		ex(n.X)
	case *Index:
		ex(n.X, n.I)
	case *Slice:
		ex(n.X, n.Lo, n.Hi)
	case *Field:
		ex(n.X)
	case *List:
		ex(n.Items...)
	case *Map:
		for i := range n.Keys {
			ex(n.Keys[i], n.Vals[i])
		}
	case *StructLit:
		ex(n.Vals...)
	case *Try:
		ex(n.X)
	case *Catch:
		ex(n.X)
		bl(n.Body)
	case *If:
		ex(n.Cond)
		bl(n.Then, n.Else)
	case *Match:
		ex(n.X)
		for _, a := range n.Arms {
			bl(a.Body)
		}
	case *Lambda:
		bl(n.Fn.Body)
	}
	return
}

// inside visits n and everything in it, also in blocks and lambdas. f says whether to go deeper.
func inside(n any, f func(any) bool) {
	if f(n) {
		for _, p := range parts(n) {
			inside(p, f)
		}
	}
}

// walk visits e and every expression in it, but not what is in blocks and lambdas.
func walk(e Expr, f func(Expr)) {
	if e != nil {
		inside(e, func(n any) bool {
			x, ok := n.(Expr)
			if ok {
				f(x)
			}
			return ok
		})
	}
}
