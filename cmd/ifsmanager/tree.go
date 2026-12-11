package main

import (
	"sort"
	"strings"

	qnxifs "github.com/oops1/qnxfs/ifs"
)

// Node — узел дерева образа.
type Node struct {
	Name     string
	Path     string        // полный путь без ведущего "/"; "" — корень
	Entry    *qnxifs.Entry // nil — каталог достроен
	Parent   *Node
	Children []*Node
}

// IsDir сообщает, каталог ли узел.
func (n *Node) IsDir() bool {
	return n.Entry == nil || n.Entry.Kind == qnxifs.KindDir
}

// Synthetic — каталог без собственной записи.
func (n *Node) Synthetic() bool { return n.Entry == nil }

// cleanPath приводит путь записи к виду "a/b/c".
func cleanPath(p string) string {
	parts := strings.Split(strings.ReplaceAll(p, "\\", "/"), "/")
	out := parts[:0]
	for _, s := range parts {
		if s != "" && s != "." {
			out = append(out, s)
		}
	}
	return strings.Join(out, "/")
}

// BuildTree строит дерево из плоского списка записей.
func BuildTree(entries []qnxifs.Entry) *Node {
	root := &Node{}
	index := map[string]*Node{"": root}
	var ensure func(path string) *Node
	ensure = func(path string) *Node {
		if n, ok := index[path]; ok {
			return n
		}
		parentPath, name := "", path
		if i := strings.LastIndexByte(path, '/'); i >= 0 {
			parentPath, name = path[:i], path[i+1:]
		}
		parent := ensure(parentPath)
		n := &Node{Name: name, Path: path, Parent: parent}
		parent.Children = append(parent.Children, n)
		index[path] = n
		return n
	}
	for i := range entries {
		e := &entries[i]
		p := cleanPath(e.Path)
		n := ensure(p)
		if n.Entry != nil && p != "" && !(n.IsDir() && e.Kind == qnxifs.KindDir) {
			// same path twice: keep both rows
			n = &Node{Name: n.Name, Path: p, Parent: n.Parent}
			n.Parent.Children = append(n.Parent.Children, n)
		}
		n.Entry = e
	}
	root.sortRec()
	return root
}

func (n *Node) sortRec() {
	sort.SliceStable(n.Children, func(i, j int) bool {
		a, b := n.Children[i], n.Children[j]
		if a.IsDir() != b.IsDir() {
			return a.IsDir()
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	for _, c := range n.Children {
		c.sortRec()
	}
}

// Find ищет узел по пути.
func (n *Node) Find(path string) *Node {
	path = cleanPath(path)
	if path == "" {
		return n
	}
	cur := n
	for _, part := range strings.Split(path, "/") {
		var next *Node
		for _, c := range cur.Children {
			if c.Name == part {
				next = c
				break
			}
		}
		if next == nil {
			return nil
		}
		cur = next
	}
	return cur
}

// Dirs возвращает дочерние каталоги.
func (n *Node) Dirs() []*Node {
	var out []*Node
	for _, c := range n.Children {
		if c.IsDir() {
			out = append(out, c)
		}
	}
	return out
}

// CountDescendants считает все вложенные узлы.
func (n *Node) CountDescendants() int {
	total := 0
	for _, c := range n.Children {
		total += 1 + c.CountDescendants()
	}
	return total
}

// Walk обходит поддерево в глубину, сам узел первым.
func (n *Node) Walk(fn func(*Node)) {
	fn(n)
	for _, c := range n.Children {
		c.Walk(fn)
	}
}

// DisplayPath — путь для показа пользователю.
func DisplayPath(p string) string { return "/" + p }

// NearestExisting поднимается к ближайшему существующему каталогу.
func (n *Node) NearestExisting(path string) *Node {
	path = cleanPath(path)
	for {
		if f := n.Find(path); f != nil && f.IsDir() {
			return f
		}
		if path == "" {
			return n
		}
		if i := strings.LastIndexByte(path, '/'); i >= 0 {
			path = path[:i]
		} else {
			path = ""
		}
	}
}
