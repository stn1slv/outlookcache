package main

import (
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/stn1slv/outlookcache/internal/hxstore"
	"github.com/stn1slv/outlookcache/internal/store"
)

type folderRec struct {
	id, parent, owner uint64
	name              string
	block             int64
}

// folderRecords collects every version of every folder record and picks
// one per folder: a version from a block in the live-block index (area A)
// wins over others. conflicts counts folders whose indexed versions
// disagree in name or parent.
func folderRecords(data []byte) (recs map[uint64]folderRec, conflicts int, err error) {
	li, err := readLiveIndex(data)
	if err != nil {
		return nil, 0, err
	}
	all := map[uint64][]folderRec{}
	if _, _, err := hxstore.Scan(data, "HxStore.hxd", func(b hxstore.Block) error {
		for _, r := range store.ReadFolderRecords(b.Payload) {
			if isID(r.ID) && isID(r.Parent) {
				all[r.ID] = append(all[r.ID], folderRec{id: r.ID, parent: r.Parent, owner: r.Owner, name: r.Name, block: b.Offset})
			}
		}
		return nil
	}); err != nil {
		return nil, 0, err
	}
	recs = map[uint64]folderRec{}
	for id, vs := range all {
		var live []folderRec
		for _, v := range vs {
			if li.indexed(v.block, 0) {
				live = append(live, v)
			}
		}
		pick := vs[len(vs)-1]
		if len(live) > 0 {
			pick = live[0]
			for _, v := range live[1:] {
				if v.name != pick.name || v.parent != pick.parent {
					conflicts++
					break
				}
			}
		}
		recs[id] = pick
	}
	return recs, conflicts, nil
}

// folderTree prints the folder records as a tree. A name is printed only
// when the redactor would print it in full (a known schema word or a whole
// synthetic probe name); otherwise only its shape. With match set, rows
// whose name equals it (case ignored) are marked; the text is not printed.
func folderTree(data []byte, r redactor, match string, w io.Writer) error {
	recs, conflicts, err := folderRecords(data)
	if err != nil {
		return err
	}
	children := map[uint64][]uint64{}
	for id, f := range recs {
		children[f.parent] = append(children[f.parent], id)
	}
	var roots []uint64
	for p := range children {
		if _, ok := recs[p]; !ok {
			roots = append(roots, p)
		}
	}
	sort.Slice(roots, func(i, j int) bool { return roots[i] < roots[j] })
	shown := map[uint64]bool{}
	var walk func(id uint64, depth int)
	walk = func(id uint64, depth int) {
		kids := children[id]
		sort.Slice(kids, func(i, j int) bool { return kids[i] < kids[j] })
		for _, k := range kids {
			if shown[k] {
				continue // a cycle
			}
			shown[k] = true
			f := recs[k]
			_, _ = fmt.Fprintf(w, "%*s%x owner=%x name=%s%s\n", 2*depth, "", k, f.owner, treeName(r, f.name), matchMark(f.name, match))
			walk(k, depth+1)
		}
	}
	for _, root := range roots {
		_, _ = fmt.Fprintf(w, "parent %x (no record)\n", root)
		walk(root, 1)
	}
	_, _ = fmt.Fprintf(w, "records=%d shown=%d not shown (parent cycle)=%d folders with conflicting indexed versions=%d\n",
		len(recs), len(shown), len(recs)-len(shown), conflicts)
	return nil
}

// probeFolderName is the strict form of a synthetic test folder name.
var probeFolderName = regexp.MustCompile(`^oc-probe-[a-z0-9-]{1,40}$`)

// probeText returns a subject quoted when it is a strict probe text
// (oc-probe- followed by lower-case words), else only its shape.
func probeText(s string) string {
	if probeFolderName.MatchString(strings.ReplaceAll(strings.ToLower(s), " ", "-")) {
		return fmt.Sprintf("%q", s)
	}
	return shape(s)
}

// treeName prints a folder name only when it is a strict probe name or a
// schema word that the redactor prints unchanged; otherwise its shape.
func treeName(r redactor, name string) string {
	if probeFolderName.MatchString(name) {
		return strconv.Quote(name)
	}
	if s := r.show(name); s == strconv.Quote(name) && !strings.Contains(strings.ToLower(name), markerPrefix) {
		return s
	}
	return shape(name)
}

func matchMark(name, match string) string {
	if match != "" && strings.EqualFold(name, match) {
		return " <== equals " + matchEnv
	}
	return ""
}
