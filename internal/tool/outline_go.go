package tool

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	treesitter "github.com/odvcencio/gotreesitter"
	goGrammar "github.com/odvcencio/gotreesitter/grammars/go"
)

const outlineGoParseTimeoutMicros = 500_000

var outlineGoLanguage = goGrammar.Language()

type goSourceSpan struct{ start, end int }

// outlineGo extracts package-scope Go declarations. The syntax tree is only
// used to identify declarations and their signatures; source text supplies the
// spelling so generics, receivers, parameter names, and explicit types survive.
func outlineGo(content []byte) ([]string, bool) {
	if !utf8.Valid(content) {
		return nil, false
	}

	tree, ok := parseOutlineGo(content)
	if !ok {
		return nil, false
	}
	defer tree.Release()

	root := tree.RootNode()
	if root == nil || !outlineGoHasPackage(root) {
		return nil, false
	}
	if root.HasErrorOrMissing() && !outlineGoAcceptNewExprErrors(root, content) {
		return nil, false
	}
	return outlineGoRows(root, content), true
}

func outlineGoAcceptNewExprErrors(root *treesitter.Node, content []byte) bool {
	// The bundled Go grammar treats new's operand as a type, so Go 1.26's
	// new(expr) can produce error or missing nodes even in valid source.
	// Accept recovery only within those calls and with declaration spans intact.
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, "", content, parser.SkipObjectResolution)
	if err != nil {
		return false
	}
	sourceFile := files.File(file.Pos())
	offset := sourceFile.Offset
	var calls []goSourceSpan
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		name, ok := call.Fun.(*ast.Ident)
		if !ok || name.Name != "new" || len(call.Args) != 1 || call.Ellipsis.IsValid() {
			return true
		}
		calls = append(calls, goSourceSpan{offset(call.Lparen) + 1, offset(call.End())})
		return false
	})
	return len(calls) > 0 && outlineGoErrorsWithin(root, calls) &&
		outlineGoMatchesDeclarations(root, file, sourceFile)
}

func outlineGoErrorsWithin(node *treesitter.Node, calls []goSourceSpan) bool {
	if !node.HasErrorOrMissing() {
		return true
	}
	if node.IsError() || node.IsMissing() {
		start, end := int(node.StartByte()), int(node.EndByte())
		i := sort.Search(len(calls), func(i int) bool { return calls[i].end >= start })
		if i == len(calls) || start < calls[i].start || end > calls[i].end {
			return false
		}
	}
	for i := 0; i < node.ChildCount(); i++ {
		if !outlineGoErrorsWithin(node.Child(i), calls) {
			return false
		}
	}
	return true
}

func outlineGoMatchesDeclarations(root *treesitter.Node, file *ast.File, sourceFile *token.File) bool {
	offset := sourceFile.Offset
	expected := []goSourceSpan{{offset(file.Package), offset(file.Name.End())}}
	for _, decl := range file.Decls {
		expected = append(expected, goSourceSpan{offset(decl.Pos()), offset(decl.End())})
	}
	for i := 0; i < root.NamedChildCount(); i++ {
		node := root.NamedChild(i)
		switch node.Type(outlineGoLanguage) {
		case "package_clause", "import_declaration", "type_declaration", "const_declaration",
			"var_declaration", "function_declaration", "method_declaration":
			if len(expected) == 0 || expected[0] != (goSourceSpan{int(node.StartByte()), int(node.EndByte())}) {
				return false
			}
			expected = expected[1:]
		}
	}
	return len(expected) == 0
}

func parseOutlineGo(content []byte) (*treesitter.Tree, bool) {
	parser := treesitter.NewParser(outlineGoLanguage)
	parser.SetTimeoutMicros(outlineGoParseTimeoutMicros)
	tree, err := parser.ParseStrict(content)
	if err != nil || tree == nil {
		if tree != nil {
			tree.Release()
		}
		return nil, false
	}
	return tree, true
}

func outlineGoHasPackage(root *treesitter.Node) bool {
	for i := 0; i < root.NamedChildCount(); i++ {
		if root.NamedChild(i).Type(outlineGoLanguage) == "package_clause" {
			return true
		}
	}
	return false
}

func outlineGoRows(root *treesitter.Node, content []byte) []string {
	rows := make([]string, 0)
	for i := 0; i < root.NamedChildCount(); i++ {
		node := root.NamedChild(i)
		var signature string
		switch node.Type(outlineGoLanguage) {
		case "package_clause":
			signature = compactGoSignature([]byte(outlineGoNodeText(node, content)))
		case "type_declaration":
			signature = outlineGoTypeDeclaration(node, content)
		case "const_declaration":
			signature = outlineGoValueDeclaration(node, content, "const_spec", "const")
		case "var_declaration":
			signature = outlineGoVarDeclaration(node, content)
		case "function_declaration", "method_declaration":
			signature = outlineGoFunction(node, content)
		default:
			continue
		}
		if signature == "" {
			continue
		}

		start := node.StartPoint().Row + 1
		end := node.EndPoint().Row + 1
		if node.EndPoint().Column == 0 && end > start {
			end--
		}
		rows = append(rows, fmt.Sprintf("%d-%d   %s", start, end, signature))
	}
	return rows
}

func outlineGoTypeDeclaration(node *treesitter.Node, source []byte) string {
	specs := make([]string, 0)
	for i := 0; i < node.NamedChildCount(); i++ {
		spec := node.NamedChild(i)
		specType := spec.Type(outlineGoLanguage)
		if specType != "type_spec" && specType != "type_alias" {
			continue
		}
		if signature := outlineGoTypeSpec(spec, source); signature != "" {
			specs = append(specs, signature)
		}
	}
	if len(specs) == 0 {
		return ""
	}
	return "type " + strings.Join(specs, "; ")
}

func outlineGoTypeSpec(spec *treesitter.Node, source []byte) string {
	start, end := int(spec.StartByte()), int(spec.EndByte())
	if start < 0 || start > end || end > len(source) {
		return ""
	}

	typeNode := spec.ChildByFieldName("type", outlineGoLanguage)
	if typeNode != nil {
		if bodyStart := outlineGoTypeBodyStart(typeNode); bodyStart >= start && bodyStart < end {
			end = bodyStart
		}
	}
	return compactGoSignature(source[start:end])
}

func outlineGoTypeBodyStart(typeNode *treesitter.Node) int {
	typ := typeNode.Type(outlineGoLanguage)
	if typ != "struct_type" && typ != "interface_type" {
		return -1
	}
	for i := 0; i < typeNode.ChildCount(); i++ {
		child := typeNode.Child(i)
		if child == nil {
			continue
		}
		childType := child.Type(outlineGoLanguage)
		if typ == "struct_type" && childType == "field_declaration_list" {
			return int(child.StartByte())
		}
		if typ == "interface_type" && childType == "{" {
			return int(child.StartByte())
		}
	}
	return -1
}

func outlineGoValueDeclaration(node *treesitter.Node, source []byte, specType, keyword string) string {
	specs := make([]string, 0)
	for i := 0; i < node.NamedChildCount(); i++ {
		spec := node.NamedChild(i)
		if spec.Type(outlineGoLanguage) == specType {
			if signature := outlineGoValueSpec(spec, source); signature != "" {
				specs = append(specs, signature)
			}
		}
	}
	if len(specs) == 0 {
		return ""
	}
	return keyword + " " + strings.Join(specs, "; ")
}

func outlineGoVarDeclaration(node *treesitter.Node, source []byte) string {
	specs := make([]string, 0)
	for i := 0; i < node.NamedChildCount(); i++ {
		child := node.NamedChild(i)
		switch child.Type(outlineGoLanguage) {
		case "var_spec":
			if signature := outlineGoValueSpec(child, source); signature != "" {
				specs = append(specs, signature)
			}
		case "var_spec_list":
			for j := 0; j < child.NamedChildCount(); j++ {
				spec := child.NamedChild(j)
				if spec.Type(outlineGoLanguage) == "var_spec" {
					if signature := outlineGoValueSpec(spec, source); signature != "" {
						specs = append(specs, signature)
					}
				}
			}
		}
	}
	if len(specs) == 0 {
		return ""
	}
	return "var " + strings.Join(specs, "; ")
}

func outlineGoValueSpec(node *treesitter.Node, source []byte) string {
	names := make([]string, 0)
	for i := 0; i < node.ChildCount(); i++ {
		child := node.Child(i)
		if child == nil || node.FieldNameForChild(i, outlineGoLanguage) != "name" || child.Type(outlineGoLanguage) != "identifier" {
			continue
		}
		if name := outlineGoNodeText(child, source); name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}

	signature := strings.Join(names, ", ")
	if typeNode := node.ChildByFieldName("type", outlineGoLanguage); typeNode != nil {
		if typ := compactGoSignature([]byte(outlineGoNodeText(typeNode, source))); typ != "" {
			signature += " " + typ
		}
	}
	return signature
}

func outlineGoFunction(node *treesitter.Node, source []byte) string {
	end := int(node.EndByte())
	if body := node.ChildByFieldName("body", outlineGoLanguage); body != nil {
		end = int(body.StartByte())
	}
	start := int(node.StartByte())
	if start < 0 || end > len(source) || start > end {
		return ""
	}
	return compactGoSignature(source[start:end])
}

func outlineGoNodeText(node *treesitter.Node, source []byte) string {
	start, end := int(node.StartByte()), int(node.EndByte())
	if start < 0 || start > end || end > len(source) {
		return ""
	}
	return string(source[start:end])
}

// compactGoSignature collapses syntax whitespace and comments outside literals
// while leaving quoted text untouched. A multiline raw string is rendered as
// an interpreted literal with the same value so the outline row stays on one
// physical line.
func compactGoSignature(source []byte) string {
	var out strings.Builder
	out.Grow(len(source))
	pendingSpace := false

	for i := 0; i < len(source); {
		c := source[i]
		if isGoSignatureSpace(c) {
			pendingSpace = true
			i++
			continue
		}
		if commentEnd, ok := goSignatureCommentEnd(source, i); ok {
			i = commentEnd
			pendingSpace = true
			continue
		}

		switch c {
		case '"', '\'':
			writeGoSpace(&out, &pendingSpace)
			i = appendGoQuotedLiteral(&out, source, i, c)
			continue
		case '`':
			writeGoSpace(&out, &pendingSpace)
			i = appendGoRawLiteral(&out, source, i)
			continue
		}

		writeGoSpace(&out, &pendingSpace)
		out.WriteByte(c)
		i++
	}
	return strings.TrimSpace(out.String())
}

func isGoSignatureSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f'
}

func goSignatureCommentEnd(source []byte, start int) (int, bool) {
	if start+1 >= len(source) || source[start] != '/' {
		return start, false
	}
	switch source[start+1] {
	case '/':
		end := start + 2
		for end < len(source) && source[end] != '\n' && source[end] != '\r' {
			end++
		}
		return end, true
	case '*':
		end := start + 2
		for end+1 < len(source) && (source[end] != '*' || source[end+1] != '/') {
			end++
		}
		if end+1 < len(source) {
			return end + 2, true
		}
		return len(source), true
	default:
		return start, false
	}
}

func writeGoSpace(out *strings.Builder, pending *bool) {
	if *pending && out.Len() > 0 {
		out.WriteByte(' ')
	}
	*pending = false
}

func appendGoQuotedLiteral(out *strings.Builder, source []byte, start int, quote byte) int {
	i := start + 1
	for i < len(source) {
		if source[i] == '\\' {
			if i+1 < len(source) {
				i += 2
			} else {
				i++
			}
			continue
		}
		if source[i] == quote {
			i++
			break
		}
		i++
	}
	out.Write(source[start:i])
	return i
}

func appendGoRawLiteral(out *strings.Builder, source []byte, start int) int {
	end := start + 1
	for end < len(source) && source[end] != '`' {
		end++
	}
	if end < len(source) {
		end++
	}
	raw := string(source[start:end])
	if strings.ContainsAny(raw, "\r\n") {
		if value, err := strconv.Unquote(raw); err == nil {
			out.WriteString(strconv.Quote(value))
			return end
		}
	}
	out.WriteString(raw)
	return end
}
