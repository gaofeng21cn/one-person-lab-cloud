// This test helper inventories the net/http registration arguments of the
// scanned files with Go's parser, so a route inventory cannot be fooled by a
// comment, a response body string or a route-shaped constant.
//
// Unlike http-surface-scan.go, this scanner keeps the HTTP method next to the
// resource and resolves the computed patterns the Cloud owner actually
// registers: a package constant, a constant concatenated with a literal
// prefix, and a range variable over a slice of route descriptors. A pattern
// this scanner cannot resolve is reported as unresolved rather than dropped,
// because a dropped route would look like a route nobody registered.
package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strconv"
	"strings"
)

type route struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	File   string `json:"file"`
	Line   int    `json:"line"`
}

type unresolved struct {
	Expression string `json:"expression"`
	File       string `json:"file"`
	Line       int    `json:"line"`
}

type inventory struct {
	Routes     []route     `json:"routes"`
	Unresolved []unresolved `json:"unresolved"`
}

var httpMethods = map[string]bool{
	"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true,
	"HEAD": true, "OPTIONS": true, "CONNECT": true, "TRACE": true,
}

func main() {
	var filenames []string
	if err := json.NewDecoder(os.Stdin).Decode(&filenames); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	result := inventory{Routes: []route{}, Unresolved: []unresolved{}}
	for _, filename := range filenames {
		scan(filename, &result)
	}
	sort.Slice(result.Routes, func(i, j int) bool {
		if result.Routes[i].Path != result.Routes[j].Path {
			return result.Routes[i].Path < result.Routes[j].Path
		}
		return result.Routes[i].Method < result.Routes[j].Method
	})
	sort.Slice(result.Unresolved, func(i, j int) bool {
		if result.Unresolved[i].File != result.Unresolved[j].File {
			return result.Unresolved[i].File < result.Unresolved[j].File
		}
		return result.Unresolved[i].Line < result.Unresolved[j].Line
	})
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func scan(filename string, result *inventory) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, nil, parser.SkipObjectResolution)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	constants := packageStringConstants(file)
	for name, value := range localStringConstants(file) {
		constants[name] = value
	}
	muxes := serveMuxNames(file)
	scopes := readParameterScopes(file)
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		patternIndex, isRegistration := registrationPatternIndex(call, muxes, scopes, constants, file)
		if !isRegistration {
			return true
		}
		position := fset.Position(call.Args[patternIndex].Pos())
		patterns, resolved := resolvePatterns(call.Args[patternIndex], constants, file, call.Pos())
		if !resolved {
			result.Unresolved = append(result.Unresolved, unresolved{
				Expression: expressionText(call.Args[patternIndex]),
				File:       position.Filename,
				Line:       position.Line,
			})
			return true
		}
		for _, pattern := range patterns {
			method, resource := splitPattern(pattern)
			result.Routes = append(result.Routes, route{
				Method: method,
				Path:   resource,
				File:   position.Filename,
				Line:   position.Line,
			})
		}
		return true
	})
}

// registrationPatternIndex finds the argument that carries the route pattern
// of a registration call, and reports whether the call is one at all.
//
// Two shapes register a route. The first is the net/http one: HandleFunc and
// Handle take the pattern as their first argument. The second is the owner
// helper shape: a function that takes the ServeMux first and the pattern
// after it, so the route is registered through the owner's own boundary
// instead of a bare net/http call.
//
// The second shape is recognised by what the call carries, not by the name of
// the helper: the first argument has to be a ServeMux this file declares, and
// the pattern has to be a route-shaped string. A helper named for anything
// else, or a call that passes a ServeMux for another reason, is not a route
// registration and is left alone. A route whose pattern this scanner cannot
// resolve is reported as unresolved rather than dropped, because a dropped
// route would look like a route nobody registered.
//
// The pattern of a helper call is whichever argument resolves to a route
// shaped string. The helper may pass a literal, a constant, a concatenation,
// or a range variable over a slice of patterns; the last one registers every
// pattern in that slice, so the scanner has to read it as the set it is.
func registrationPatternIndex(call *ast.CallExpr, muxes map[string]bool, scopes parameterScopes, constants map[string]string, file *ast.File) (int, bool) {
	if selector, ok := call.Fun.(*ast.SelectorExpr); ok {
		if selector.Sel.Name == "HandleFunc" || selector.Sel.Name == "Handle" {
			if identifier, ok := call.Args[0].(*ast.Ident); ok {
				// A registration helper registers whatever pattern its caller
				// passes. The wrapper is not a route of its own: the routes
				// are the calls that name a pattern.
				if scopes.enclosing(call.Pos()).has(identifier.Name) {
					return 0, false
				}
			}
			return 0, true
		}
	}
	identifier, ok := call.Args[0].(*ast.Ident)
	if !ok || !muxes[identifier.Name] {
		return 0, false
	}
	for index := 1; index < len(call.Args); index++ {
		if !mayCarryPattern(call.Args[index]) {
			continue
		}
		patterns, resolved := resolvePatterns(call.Args[index], constants, file, call.Pos())
		if !resolved {
			continue
		}
		for _, pattern := range patterns {
			if looksLikeRoutePattern(pattern) {
				return index, true
			}
		}
	}
	return 0, false
}

// mayCarryPattern reports whether an expression could carry a route pattern.
// An argument that is a function, a composite literal or a call result is
// never the pattern of the registration.
func mayCarryPattern(expression ast.Expr) bool {
	switch expression.(type) {
	case *ast.BasicLit, *ast.Ident, *ast.BinaryExpr, *ast.SelectorExpr:
		return true
	}
	return false
}

// parameterScope is the set of parameter names of one function, with the
// source range its body covers.
type parameterScope struct {
	start token.Pos
	end   token.Pos
	names map[string]bool
}

func (scope parameterScope) has(name string) bool {
	return scope.names[name]
}

// parameterScopes reads, for every function in the file, the names of its
// parameters and the range its body covers.
func readParameterScopes(file *ast.File) parameterScopes {
	scopes := parameterScopes{}
	for _, declaration := range file.Decls {
		function, ok := declaration.(*ast.FuncDecl)
		if !ok || function.Body == nil {
			continue
		}
		names := map[string]bool{}
		for _, parameter := range function.Type.Params.List {
			for _, name := range parameter.Names {
				names[name.Name] = true
			}
		}
		scopes = append(scopes, parameterScope{
			start: function.Body.Pos(),
			end:   function.Body.End(),
			names: names,
		})
	}
	return scopes
}

// parameterScopes is the set of parameter scopes in one file.
type parameterScopes []parameterScope

// enclosing returns the scope that contains the given position, and an empty
// scope when the position is outside every function body.
func (scopes parameterScopes) enclosing(position token.Pos) parameterScope {
	for _, scope := range scopes {
		if position >= scope.start && position < scope.end {
			return scope
		}
	}
	return parameterScope{names: map[string]bool{}}
}

// looksLikeRoutePattern reports whether a string is a route pattern: either a
// resource path, or an HTTP method followed by a resource path.
func looksLikeRoutePattern(pattern string) bool {
	method, resource := splitPattern(pattern)
	if method == "" && !strings.HasPrefix(pattern, "/") {
		return false
	}
	return strings.HasPrefix(resource, "/")
}

// serveMuxNames reads the names this file uses for a ServeMux: a parameter or
// a variable of type *http.ServeMux, or the value http.NewServeMux() returns.
func serveMuxNames(file *ast.File) map[string]bool {
	names := map[string]bool{}
	ast.Inspect(file, func(node ast.Node) bool {
		switch typed := node.(type) {
		case *ast.FuncDecl:
			for _, parameter := range typed.Type.Params.List {
				if isServeMuxType(parameter.Type) {
					for _, name := range parameter.Names {
						names[name.Name] = true
					}
				}
			}
		case *ast.ValueSpec:
			if typed.Type != nil && isServeMuxType(typed.Type) {
				for _, name := range typed.Names {
					names[name.Name] = true
				}
			}
		case *ast.AssignStmt:
			if len(typed.Lhs) != len(typed.Rhs) {
				return true
			}
			for index, right := range typed.Rhs {
				if !isNewServeMuxCall(right) {
					continue
				}
				if left, ok := typed.Lhs[index].(*ast.Ident); ok {
					names[left.Name] = true
				}
			}
		}
		return true
	})
	return names
}

// isServeMuxType reports whether a type expression is *http.ServeMux or
// the BFF's routeRegistrar interface.
func isServeMuxType(expression ast.Expr) bool {
	if ident, ok := expression.(*ast.Ident); ok && ident.Name == "routeRegistrar" {
		return true
	}
	pointer, ok := expression.(*ast.StarExpr)
	if !ok {
		return false
	}
	selector, ok := pointer.X.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := selector.X.(*ast.Ident)
	return ok && pkg.Name == "http" && selector.Sel.Name == "ServeMux"
}

// isNewServeMuxCall reports whether an expression is http.NewServeMux().
func isNewServeMuxCall(expression ast.Expr) bool {
	call, ok := expression.(*ast.CallExpr)
	if !ok {
		return false
	}
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := selector.X.(*ast.Ident)
	return ok && pkg.Name == "http" && selector.Sel.Name == "NewServeMux"
}

// splitPattern separates the optional HTTP method from the resource. A pattern
// without a method registers every method on that resource.
func splitPattern(pattern string) (string, string) {
	method, resource, found := strings.Cut(pattern, " ")
	if !found || !httpMethods[method] {
		return "", pattern
	}
	return method, resource
}

// packageStringConstants reads the package level string constants, so a route
// written as a named constant is inventoried with the value it registers.
func packageStringConstants(file *ast.File) map[string]string {
	constants := map[string]string{}
	for _, declaration := range file.Decls {
		general, ok := declaration.(*ast.GenDecl)
		if !ok || general.Tok != token.CONST {
			continue
		}
		for _, spec := range general.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for index, name := range value.Names {
				if index >= len(value.Values) {
					continue
				}
				literal, ok := value.Values[index].(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					continue
				}
				unquoted, err := strconv.Unquote(literal.Value)
				if err != nil {
					continue
				}
				constants[name.Name] = unquoted
			}
		}
	}
	return constants
}

// localStringConstants reads the string constants a function declares, so a
// route a function names in its own constant is inventoried with the value it
// registers. A local constant shadows a package level one of the same name,
// which is what Go itself does, so the local value is the one that registers.
func localStringConstants(file *ast.File) map[string]string {
	constants := map[string]string{}
	ast.Inspect(file, func(node ast.Node) bool {
		declaration, ok := node.(*ast.GenDecl)
		if !ok || declaration.Tok != token.CONST {
			return true
		}
		for _, spec := range declaration.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for index, name := range value.Names {
				if index >= len(value.Values) {
					continue
				}
				literal, ok := value.Values[index].(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					continue
				}
				unquoted, err := strconv.Unquote(literal.Value)
				if err != nil {
					continue
				}
				constants[name.Name] = unquoted
			}
		}
		return true
	})
	return constants
}

// resolvePatterns turns a registration argument into the concrete route
// patterns it registers.
func resolvePatterns(expression ast.Expr, constants map[string]string, file *ast.File, use token.Pos) ([]string, bool) {
	switch typed := expression.(type) {
	case *ast.BasicLit:
		if typed.Kind != token.STRING {
			return nil, false
		}
		unquoted, err := strconv.Unquote(typed.Value)
		if err != nil {
			return nil, false
		}
		return []string{unquoted}, true
	case *ast.Ident:
		value, ok := constants[typed.Name]
		if !ok {
			// A range variable over a slice of strings.
			return rangeStringValues(file, typed.Name, use)
		}
		return []string{value}, true
	case *ast.BinaryExpr:
		if typed.Op != token.ADD {
			return nil, false
		}
		left, leftOK := resolvePatterns(typed.X, constants, file, use)
		right, rightOK := resolvePatterns(typed.Y, constants, file, use)
		if !leftOK || !rightOK {
			return nil, false
		}
		combined := make([]string, 0, len(left)*len(right))
		for _, prefix := range left {
			for _, suffix := range right {
				combined = append(combined, prefix+suffix)
			}
		}
		return combined, true
	case *ast.SelectorExpr:
		// route.path over a slice of route descriptors.
		field := typed.Sel
		receiver, ok := typed.X.(*ast.Ident)
		if !ok {
			return nil, false
		}
		return descriptorFieldValues(file, receiver.Name, field.Name, use)
	}
	return nil, false
}

// descriptorFieldValues reads the values a range variable takes for one field
// of the route descriptor slice it ranges over. The descriptor is an anonymous
// struct, so the field index is read from the declared field order rather than
// assumed from the literal's position.
//
// Only the range the value is read in decides the values. Another loop in the
// same file that happens to use the same variable name is a different fact.
func descriptorFieldValues(file *ast.File, variable string, field string, use token.Pos) ([]string, bool) {
	values := []string{}
	found := false
	ast.Inspect(file, func(node ast.Node) bool {
		loop, ok := node.(*ast.RangeStmt)
		if !ok {
			return true
		}
		if loop.Value == nil || loop.Value.(*ast.Ident).Name != variable {
			return true
		}
		if !encloses(loop, use) {
			return true
		}
		composite, ok := loop.X.(*ast.CompositeLit)
		if !ok {
			return true
		}
		index, ok := descriptorFieldIndex(composite.Type, field)
		if !ok {
			return true
		}
		for _, element := range composite.Elts {
			item, ok := element.(*ast.CompositeLit)
			if !ok {
				continue
			}
			value, ok := descriptorFieldValue(item, index, field)
			if !ok {
				continue
			}
			values = append(values, value)
			found = true
		}
		return true
	})
	return values, found
}

// descriptorFieldIndex finds the position of a named field in the descriptor
// struct type.
func descriptorFieldIndex(typeExpression ast.Expr, field string) (int, bool) {
	structure, ok := typeExpression.(*ast.StructType)
	if !ok {
		array, isArray := typeExpression.(*ast.ArrayType)
		if !isArray {
			return 0, false
		}
		structure, ok = array.Elt.(*ast.StructType)
		if !ok {
			return 0, false
		}
	}
	for index, member := range structure.Fields.List {
		for _, name := range member.Names {
			if name.Name == field {
				return index, true
			}
		}
	}
	return 0, false
}

// descriptorFieldValue reads one field of a descriptor literal, whether the
// literal names the field or positions it.
func descriptorFieldValue(item *ast.CompositeLit, index int, field string) (string, bool) {
	for _, entry := range item.Elts {
		pair, ok := entry.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := pair.Key.(*ast.Ident)
		if !ok || key.Name != field {
			continue
		}
		literal, ok := pair.Value.(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return "", false
		}
		unquoted, err := strconv.Unquote(literal.Value)
		if err != nil {
			return "", false
		}
		return unquoted, true
	}
	if index >= len(item.Elts) {
		return "", false
	}
	literal, ok := item.Elts[index].(*ast.BasicLit)
	if !ok || literal.Kind != token.STRING {
		return "", false
	}
	unquoted, err := strconv.Unquote(literal.Value)
	if err != nil {
		return "", false
	}
	return unquoted, true
}

// rangeStringValues reads the values a range variable takes over a slice of
// string literals.
//
// Only the range the value is read in decides the values. Another loop in the
// same file that happens to use the same variable name is a different fact.
func rangeStringValues(file *ast.File, variable string, use token.Pos) ([]string, bool) {
	values := []string{}
	found := false
	ast.Inspect(file, func(node ast.Node) bool {
		loop, ok := node.(*ast.RangeStmt)
		if !ok {
			return true
		}
		if loop.Value == nil || loop.Value.(*ast.Ident).Name != variable {
			return true
		}
		if !encloses(loop, use) {
			return true
		}
		composite, ok := loop.X.(*ast.CompositeLit)
		if !ok {
			return true
		}
		for _, element := range composite.Elts {
			literal, ok := element.(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				continue
			}
			unquoted, err := strconv.Unquote(literal.Value)
			if err != nil {
				continue
			}
			values = append(values, unquoted)
			found = true
		}
		return true
	})
	return values, found
}

// encloses reports whether a range statement is the one a use site reads.
func encloses(loop *ast.RangeStmt, use token.Pos) bool {
	if use == token.NoPos {
		return true
	}
	return loop.Pos() < use && use < loop.End()
}

// expressionText renders an expression back to source so an unresolved
// registration can be reported without guessing.
func expressionText(expression ast.Expr) string {
	switch typed := expression.(type) {
	case *ast.BasicLit:
		return typed.Value
	case *ast.Ident:
		return typed.Name
	case *ast.BinaryExpr:
		return expressionText(typed.X) + " + " + expressionText(typed.Y)
	case *ast.SelectorExpr:
		return expressionText(typed.X) + "." + expressionText(typed.Sel)
	}
	return "expression"
}
