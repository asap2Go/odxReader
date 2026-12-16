package odxReader

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// Database is a set of ODX files that belong together: the content of a
// PDX archive, or the files that were read at once. Links between the
// files are resolved within it.
type Database struct {
	_ [0]func() // no ==, so that fields of any type can be added (see doc.go)

	// Files are the ODX files in the order of their names.
	Files []*File
	// Other names the entries of a PDX archive that are no ODX files
	// (the catalog, program code, documents). They are not read.
	Other []string

	warnings []Warning
	skipped  int // warnings beyond maxWarnings

	layers     []*Layer            // in the order of the files, see Layers
	byName     map[string][]*Layer // by SHORT-NAME
	categories map[string][]*File  // by the name of the category element and its SHORT-NAME
	files      map[*Element]*File  // by the root of the file
	ids        map[string][]*File  // the files that hold an element with an ID
	byElement  map[*Element]*Layer // by the element of the layer

	// what decoding and encoding made ready, by the element it was made
	// of: data objects, coded types, lists of parameters
	ready sync.Map
}

// File is one ODX file.
type File struct {
	_ [0]func() // no ==, so that fields of any type can be added (see doc.go)

	// Name is the name of the file, inside an archive with its folders.
	Name string
	// Root is the element ODX.
	Root *Element
	// Category is the element inside the root that holds the content.
	// Its name says what kind of file it is: DIAG-LAYER-CONTAINER,
	// COMPARAM-SPEC, COMPARAM-SUBSET, FLASH, VEHICLE-INFO-SPEC ...
	Category *Element
	// Version is the version of the format the file declares
	// (MODEL-VERSION), for example 2.2.0.
	Version string

	ids    map[string]*Element
	origin origin
}

// origin says where the files are that an ODX file names (flash data):
// in the folder of the file, or in the archive it came from.
type origin struct {
	dir     string
	archive string
}

// ShortName returns the SHORT-NAME of the category of the file.
func (f *File) ShortName() string { return f.Category.ShortName() }

// ByID returns the element of the file with that ID, nil if there is
// none.
func (f *File) ByID(id string) *Element { return f.ids[id] }

// maxFileSize is the largest ODX file that is read from an archive. An
// entry of an archive says how large it is when unpacked; a larger one
// is refused before memory is taken for it.
const maxFileSize = 1 << 30

// maxWarnings is the number of warnings a database keeps.
const maxWarnings = 200

// document is a file as it was found: its name, its bytes and where
// it was found.
type document struct {
	name   string
	data   []byte
	origin origin
}

// ReadFile reads a PDX archive or a single ODX file. The kind is told
// from the content, not from the name: an archive is a ZIP file.
func ReadFile(name string) (*Database, error) {
	return ReadFiles(name)
}

// ReadFiles reads ODX files and PDX archives that belong together into
// one database, for example the files of an unpacked archive.
func ReadFiles(names ...string) (*Database, error) {
	start := time.Now()
	db, err := readFiles(names)
	if err != nil {
		logger().Error("ODX files could not be read", "files", names, "err", err)
		return nil, err
	}
	logger().Debug("ODX files read", "files", len(db.Files), "warnings", len(db.warnings)+db.skipped, "duration", time.Since(start))
	return db, nil
}

func readFiles(names []string) (*Database, error) {
	if len(names) == 0 {
		return nil, errors.New("no file given")
	}
	var docs []document
	var other []string
	for _, name := range names {
		data, err := os.ReadFile(name)
		if err != nil {
			return nil, err
		}
		if !bytes.HasPrefix(data, []byte("PK")) {
			docs = append(docs, document{filepath.Base(name), data, origin{dir: filepath.Dir(name)}})
			continue
		}
		inside, rest, err := unpack(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(name), err)
		}
		for i := range inside {
			inside[i].origin = origin{archive: name}
		}
		docs = append(docs, inside...)
		other = append(other, rest...)
	}
	db, err := build(docs)
	if err != nil {
		return nil, err
	}
	db.Other = other
	return db, nil
}

// isODX reports whether a file name has one of the extensions of ODX
// files: odx, or odx with the letters of a category (odx-d, odx-cs).
func isODX(name string) bool {
	ext := strings.ToLower(path.Ext(name))
	return ext == ".odx" || strings.HasPrefix(ext, ".odx-")
}

// unpack returns the ODX files of a PDX archive and the names of its
// other entries.
func unpack(data []byte) (docs []document, other []string, err error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, nil, err
	}
	for _, entry := range archive.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		if !isODX(entry.Name) {
			other = append(other, entry.Name)
			continue
		}
		if entry.UncompressedSize64 > maxFileSize {
			return nil, nil, fmt.Errorf("%s: larger than %d bytes", entry.Name, maxFileSize)
		}
		r, err := entry.Open()
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", entry.Name, err)
		}
		// the size an entry declares is not trusted: no more is read
		content, err := io.ReadAll(io.LimitReader(r, maxFileSize+1))
		r.Close()
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", entry.Name, err)
		}
		if len(content) > maxFileSize {
			return nil, nil, fmt.Errorf("%s: larger than %d bytes", entry.Name, maxFileSize)
		}
		docs = append(docs, document{name: entry.Name, data: content})
	}
	if len(docs) == 0 {
		return nil, nil, errors.New("the archive holds no ODX file")
	}
	return docs, other, nil
}

// build parses the documents and connects them.
func build(docs []document) (*Database, error) {
	sort.SliceStable(docs, func(i, j int) bool { return docs[i].name < docs[j].name })
	files := make([]*File, len(docs))
	errs := make([]error, len(docs))
	var wg sync.WaitGroup
	slots := make(chan struct{}, runtime.GOMAXPROCS(0))
	for i := range docs {
		wg.Add(1)
		slots <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-slots }()
			errs[i] = guarded(func() (err error) {
				files[i], err = parseFile(docs[i])
				return err
			})
			if errs[i] == nil {
				logger().Debug("ODX file parsed", "file", docs[i].name, "bytes", len(docs[i].data))
			}
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			return nil, fmt.Errorf("%s: %w", docs[i].name, err)
		}
	}
	db := &Database{Files: files, byName: map[string][]*Layer{}, categories: map[string][]*File{},
		files: map[*Element]*File{}, byElement: map[*Element]*Layer{}, ids: map[string][]*File{}}
	for _, f := range files {
		db.files[f.Root] = f
		for id := range f.ids {
			db.ids[id] = append(db.ids[id], f)
		}
		key := f.Category.Name + "\x00" + f.ShortName()
		db.categories[key] = append(db.categories[key], f)
		for _, group := range f.Category.Children {
			for _, e := range group.Children {
				if !layerKinds[e.Name] || group.Name != e.Name+"S" {
					continue
				}
				l := &Layer{Kind: e.Name, ShortName: e.ShortName(), LongName: e.Value("LONG-NAME"), ID: e.Attr("ID"),
					Element: e, File: f, db: db, visible: map[Class][]Object{}}
				db.layers = append(db.layers, l)
				db.byName[l.ShortName] = append(db.byName[l.ShortName], l)
				db.byElement[e] = l
			}
		}
	}
	for _, l := range db.layers {
		if same := db.byName[l.ShortName]; len(same) > 1 && same[0] == l {
			db.warn(l.Element, "%d diagnostic layers have the name %s; a link to it leads to the one in %s", len(same), l.ShortName, l.File.Name)
		}
	}
	db.checkLinks()
	for _, l := range db.layers {
		l.connect()
	}
	for _, l := range db.layers {
		l.resolve()
	}
	db.checkFlash()
	return db, nil
}

// guarded runs f and turns a panic of it into an error. The files are
// read in goroutines of their own, where no caller could catch one: it
// would end the program.
func guarded(f func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("the file could not be read (an error of the library): %v", r)
		}
	}()
	return f()
}

// parseFile reads one ODX file and collects its IDs.
func parseFile(doc document) (*File, error) {
	root, err := parseElements(doc.data)
	if err != nil {
		return nil, err
	}
	if root.Name != "ODX" {
		return nil, fmt.Errorf("the root element is %s, not ODX", root.Name)
	}
	if len(root.Children) != 1 {
		return nil, fmt.Errorf("the element ODX holds %d elements, not one category", len(root.Children))
	}
	f := &File{Name: doc.name, Root: root, Category: root.Children[0], Version: root.Attr("MODEL-VERSION"), ids: map[string]*Element{}, origin: doc.origin}
	var twice string
	root.walk(func(e *Element) {
		if id := e.Attr("ID"); id != "" {
			if _, known := f.ids[id]; known && twice == "" {
				twice = id
			} else if !known {
				f.ids[id] = e
			}
		}
	})
	if twice != "" {
		return nil, fmt.Errorf("the ID %s is given to more than one element", twice)
	}
	return f, nil
}

// A Warning is something in a file that the reader put right, left out
// or could not resolve.
type Warning struct {
	File    string   // the file, as File.Name
	Element *Element // the element it is about; nil when it is about the file as a whole
	Message string   // without the file name
}

// String returns the warning in one line: the name of the file, a
// colon and the message.
func (w Warning) String() string {
	if w.File == "" {
		return w.Message
	}
	return w.File + ": " + w.Message
}

// warn notes something that is wrong with the data and does not keep it
// from being read. e is the element it is about, which also names the
// file.
func (db *Database) warn(e *Element, format string, args ...any) {
	if len(db.warnings) >= maxWarnings {
		db.skipped++
		// the text is of use to the log only, and only if it takes warnings
		if log := logger(); log.Enabled(context.Background(), slog.LevelWarn) {
			log.Warn(db.warning(e, format, args).String())
		}
		return
	}
	w := db.warning(e, format, args)
	db.warnings = append(db.warnings, w)
	logger().Warn(w.String())
}

func (db *Database) warning(e *Element, format string, args []any) Warning {
	w := Warning{Element: e, Message: fmt.Sprintf(format, args...)}
	if f := db.FileOf(e); f != nil {
		w.File = f.Name
	}
	return w
}

// Warnings returns what is wrong with the data although it could be
// read: links that lead nowhere, names that are not unique, objects that
// a layer inherits from two sides. The first 200 are kept, in the order
// in which they were found; SkippedWarnings says how many more there
// were.
func (db *Database) Warnings() []Warning { return append([]Warning(nil), db.warnings...) }

// SkippedWarnings returns how many warnings there were beyond those that
// Warnings returns. They are logged all the same, see SetLogger.
func (db *Database) SkippedWarnings() int { return db.skipped }

// Layers returns the diagnostic layers of all files: protocols,
// functional groups, base variants, ECU variants and shared data, in the
// order of the files and, inside a file, in the order of the file.
func (db *Database) Layers() []*Layer { return append([]*Layer(nil), db.layers...) }

// Layer returns the diagnostic layer with that SHORT-NAME, nil if there
// is none.
func (db *Database) Layer(shortName string) *Layer {
	if same := db.byName[shortName]; len(same) > 0 {
		return same[0]
	}
	return nil
}

// LayerOf returns the diagnostic layer an element is part of, nil for
// an element outside the layers.
func (db *Database) LayerOf(e *Element) *Layer {
	for ; e != nil; e = e.parent {
		if l := db.byElement[e]; l != nil {
			return l
		}
	}
	return nil
}

// FileOf returns the file an element is part of.
func (db *Database) FileOf(e *Element) *File {
	if e == nil {
		return nil
	}
	return db.files[e.root()]
}

// categoryOf names the category element a DOCTYPE stands for.
var categoryOf = map[string]string{
	"CONTAINER":                "DIAG-LAYER-CONTAINER",
	"COMPARAM-SPEC":            "COMPARAM-SPEC",
	"COMPARAM-SUBSET":          "COMPARAM-SUBSET",
	"FLASH":                    "FLASH",
	"MULTIPLE-ECU-JOB-SPEC":    "MULTIPLE-ECU-JOB-SPEC",
	"VEHICLE-INFO-SPEC":        "VEHICLE-INFO-SPEC",
	"ECU-CONFIG":               "ECU-CONFIG",
	"FUNCTION-DICTIONARY-SPEC": "FUNCTION-DICTIONARY",
}

// IsRef reports whether an element is a link to another element by its
// ID: an element with the attribute ID-REF, such as REQUEST-REF.
// Target follows it.
func IsRef(e *Element) bool { return e != nil && e.Attr("ID-REF") != "" }

// Target returns the element a link leads to, nil if it leads nowhere.
// A link names the ID of its target and, when the target is in another
// file or layer, that one by DOCTYPE and DOCREF; without them the target
// is in the file of the link. A link without them whose target is not
// in its file is followed all the same when exactly one file of the
// database has an element with the ID; a warning names such links.
func (db *Database) Target(link *Element) *Element {
	target, why := db.target(link)
	if target == nil && why == "" {
		target, _ = db.elsewhere(link)
	}
	return target
}

// elsewhere finds the target of a link that names no file (target
// gave neither a target nor a reason) in the other files, if exactly
// one has an element with the ID.
func (db *Database) elsewhere(link *Element) (*Element, *File) {
	if holders := db.ids[link.Attr("ID-REF")]; len(holders) == 1 {
		return holders[0].ids[link.Attr("ID-REF")], holders[0]
	}
	return nil, nil
}

// target resolves a link as the standard says and says why it cannot
// be resolved. For a link without DOCREF whose file lacks the ID both
// results are empty: elsewhere may still find it.
func (db *Database) target(link *Element) (*Element, string) {
	id := link.Attr("ID-REF")
	if id == "" {
		return nil, "it has no ID-REF"
	}
	docType, docRef := link.Attr("DOCTYPE"), link.Attr("DOCREF")
	var f *File
	switch {
	case docRef == "" && docType == "":
		f = db.FileOf(link)
	case docType == "LAYER":
		l := db.Layer(docRef)
		if l == nil {
			return nil, "there is no diagnostic layer " + docRef
		}
		f = l.File
	default:
		category, known := categoryOf[docType]
		if !known {
			return nil, fmt.Sprintf("DOCTYPE %q is not known", docType)
		}
		same := db.categories[category+"\x00"+docRef]
		if len(same) == 0 {
			return nil, fmt.Sprintf("there is no %s %s", category, docRef)
		}
		f = same[0]
	}
	if f == nil {
		return nil, "the link is not part of a file"
	}
	if target := f.ids[id]; target != nil {
		return target, ""
	}
	if docRef == "" && docType == "" {
		return nil, ""
	}
	return nil, fmt.Sprintf("%s has no element with the ID %s", f.Name, id)
}

// checkLinks notes every link that leads nowhere.
func (db *Database) checkLinks() {
	for _, f := range db.Files {
		f.Root.walk(func(e *Element) {
			if !IsRef(e) {
				return
			}
			target, why := db.target(e)
			switch {
			case target != nil:
			case why != "":
				db.warn(e, "%s in %s leads nowhere: %s", e.Name, e.parent.path(), why)
			default:
				if _, holder := db.elsewhere(e); holder != nil {
					db.warn(e, "%s in %s names no file (DOCREF) and %s has no element with the ID %s; the one in %s is used",
						e.Name, e.parent.path(), f.Name, e.Attr("ID-REF"), holder.Name)
				} else {
					db.warn(e, "%s in %s leads nowhere: %s has no element with the ID %s", e.Name, e.parent.path(), f.Name, e.Attr("ID-REF"))
				}
			}
		})
	}
}
