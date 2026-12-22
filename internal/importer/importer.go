// Package importer sniffs a file the user wants to import and reports what
// it actually contains, independent of its file extension. Detection is
// read-only: nothing is extracted, installed, or executed. The caller shows
// the Detection to the user and routes the file to the matching installer
// only after confirmation.
package importer

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

// Kind is the detected content type of an importable file.
type Kind string

const (
	KindUnknown    Kind = "unknown"
	KindMCPack     Kind = "mcpack"     // single resource/behavior/skin pack
	KindMCAddon    Kind = "mcaddon"    // bundle of several packs
	KindMCWorld    Kind = "mcworld"    // exported world (level.dat)
	KindMCTemplate Kind = "mctemplate" // world template pack
	KindMCMod      Kind = "mcmod"      // native mod zip (manifest + DLL)
	KindDLL        Kind = "dll"        // raw native DLL, needs the manifest form
	KindShaderZip  Kind = "shader-zip" // zip of RenderDragon materials, no pack manifest
)

// Manifest is the parsed pack manifest.json (Bedrock pack format). Version
// fields accept both the [1, 2, 3] array form and the "1.2.3" string form
// and are normalized to dotted strings.
type Manifest struct {
	FormatVersion int              `json:"format_version"`
	Header        ManifestHeader   `json:"header"`
	Modules       []ManifestModule `json:"modules"`
}

// ManifestHeader is the "header" object of a pack manifest.
type ManifestHeader struct {
	Name             string `json:"name"`
	Description      string `json:"description,omitempty"`
	UUID             string `json:"uuid"`
	Version          string `json:"version"`
	MinEngineVersion string `json:"min_engine_version,omitempty"`
}

// ManifestModule is one entry of the manifest "modules" array. Type is
// e.g. "resources", "data", "script", "skin_pack" or "world_template".
type ManifestModule struct {
	Type    string `json:"type"`
	UUID    string `json:"uuid"`
	Version string `json:"version"`
}

// Detection is the result of sniffing one file.
type Detection struct {
	Kind Kind `json:"kind"`
	// Entries lists the zip entry names (slash-separated, directories
	// excluded). Empty for non-zip files.
	Entries []string `json:"entries,omitempty"`
	// Manifest is the first pack manifest found, when the file has one.
	Manifest *Manifest `json:"manifest,omitempty"`
	// DLLManifest is the native-mod manifest.json, when the file is a
	// .mcmod-style zip that carries one.
	DLLManifest *DLLManifestForm `json:"dllManifest,omitempty"`
	// Extension is the lowercased file extension without the dot ("" if
	// none). It is a hint only; Kind always comes from the content.
	Extension string `json:"extension,omitempty"`
	// HasMaterials reports RenderDragon .material.bin entries, which is
	// what makes a plain zip a shader zip.
	HasMaterials bool `json:"hasMaterials,omitempty"`
	// Warnings lists non-fatal problems worth showing the user (extension
	// mismatch, unsafe entry paths, unparseable manifest, ...).
	Warnings []string `json:"warnings,omitempty"`
}

const (
	// MaxEntries bounds how many zip entries are inspected/listed.
	MaxEntries = 10000
	// MaxManifestBytes bounds a manifest.json read during detection.
	MaxManifestBytes = 1 << 20
)

// Detect sniffs the file at path. The extension is used only as a hint for
// warnings; the kind is decided by magic bytes and zip contents.
func Detect(filePath string) (Detection, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return Detection{}, fmt.Errorf("importer: open %s: %w", filePath, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Detection{}, fmt.Errorf("importer: stat %s: %w", filePath, err)
	}
	if info.IsDir() {
		return Detection{Kind: KindUnknown, Extension: extensionOf(filePath),
			Warnings: []string{"path is a directory, not a file"}}, nil
	}
	return DetectReaderAt(path.Base(strings.ReplaceAll(filePath, "\\", "/")), f, info.Size())
}

// DetectBytes sniffs an in-memory file. name supplies the extension hint.
func DetectBytes(name string, data []byte) (Detection, error) {
	return DetectReaderAt(name, bytes.NewReader(data), int64(len(data)))
}

// DetectReaderAt sniffs a file exposed as an io.ReaderAt of the given size.
func DetectReaderAt(name string, r io.ReaderAt, size int64) (Detection, error) {
	det := Detection{Kind: KindUnknown, Extension: extensionOf(name)}
	if size == 0 {
		det.Warnings = append(det.Warnings, "file is empty")
		return det, nil
	}
	head := make([]byte, min(size, 512))
	if _, err := r.ReadAt(head, 0); err != nil && err != io.EOF {
		return det, fmt.Errorf("importer: read header: %w", err)
	}

	switch {
	case isPE(head, r, size):
		det.Kind = KindDLL
		det.warnExtensionMismatch()
		return det, nil
	case isZipMagic(head):
		return detectZip(det, r, size)
	default:
		if len(head) >= 2 && head[0] == 'M' && head[1] == 'Z' {
			det.Warnings = append(det.Warnings, "starts with MZ but is not a valid PE executable")
		}
		det.warnExtensionMismatch()
		return det, nil
	}
}

// isPE reports whether the file is a Windows PE image (a DLL or EXE):
// "MZ" DOS header whose e_lfanew points at a "PE\0\0" signature.
func isPE(head []byte, r io.ReaderAt, size int64) bool {
	if len(head) < 0x40 || head[0] != 'M' || head[1] != 'Z' {
		return false
	}
	peOff := int64(binary.LittleEndian.Uint32(head[0x3c:0x40]))
	if peOff <= 0 || peOff+4 > size {
		return false
	}
	sig := make([]byte, 4)
	if _, err := r.ReadAt(sig, peOff); err != nil {
		return false
	}
	return sig[0] == 'P' && sig[1] == 'E' && sig[2] == 0 && sig[3] == 0
}

func isZipMagic(head []byte) bool {
	return len(head) >= 4 && head[0] == 'P' && head[1] == 'K' &&
		((head[2] == 0x03 && head[3] == 0x04) || // local file header
			(head[2] == 0x05 && head[3] == 0x06) || // empty archive
			(head[2] == 0x07 && head[3] == 0x08)) // spanned archive
}

func detectZip(det Detection, r io.ReaderAt, size int64) (Detection, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		det.Warnings = append(det.Warnings, "zip magic present but archive is unreadable: "+err.Error())
		det.warnExtensionMismatch()
		return det, nil
	}
	if len(zr.File) > MaxEntries {
		det.Warnings = append(det.Warnings,
			fmt.Sprintf("archive has %d entries; only the first %d were inspected", len(zr.File), MaxEntries))
	}

	var (
		manifestFiles []*zip.File // every manifest.json, any depth
		levelDat      bool
		nestedPacks   int // .mcpack/.mcaddon entries inside the zip
		dllEntries    []string
	)
	for i, f := range zr.File {
		if i >= MaxEntries {
			break
		}
		name := strings.ReplaceAll(f.Name, "\\", "/")
		if strings.HasSuffix(name, "/") {
			continue
		}
		det.Entries = append(det.Entries, name)
		if isUnsafeEntryPath(name) {
			det.Warnings = append(det.Warnings, "unsafe entry path: "+name)
		}
		lower := strings.ToLower(name)
		base := path.Base(lower)
		switch {
		case base == "manifest.json":
			manifestFiles = append(manifestFiles, f)
		case base == "level.dat" && depth(name) <= 2:
			levelDat = true
		case strings.HasSuffix(lower, ".mcpack") || strings.HasSuffix(lower, ".mcaddon"):
			nestedPacks++
		case strings.HasSuffix(lower, ".dll"):
			dllEntries = append(dllEntries, name)
		}
		if strings.HasSuffix(lower, ".material.bin") {
			det.HasMaterials = true
		}
	}

	// Parse manifests: a pack manifest has header/modules; a native-mod
	// manifest has name/entry/type. A zip can in principle carry both.
	packManifests := 0
	worldTemplate := false
	for _, mf := range manifestFiles {
		data, readErr := readZipEntry(mf, MaxManifestBytes)
		if readErr != nil {
			det.Warnings = append(det.Warnings, "cannot read "+mf.Name+": "+readErr.Error())
			continue
		}
		if pm, ok := parsePackManifest(data); ok {
			packManifests++
			if det.Manifest == nil {
				det.Manifest = pm
			}
			for _, m := range pm.Modules {
				if strings.EqualFold(m.Type, "world_template") {
					worldTemplate = true
				}
			}
			continue
		}
		if dm, ok := parseDLLManifest(data); ok {
			if det.DLLManifest == nil {
				det.DLLManifest = dm
			}
			continue
		}
		det.Warnings = append(det.Warnings, "manifest.json is neither a pack manifest nor a mod manifest: "+mf.Name)
	}

	switch {
	case worldTemplate:
		// A world template is a pack (manifest with a world_template
		// module) that also carries the world data.
		det.Kind = KindMCTemplate
	case levelDat && det.Extension == "mctemplate":
		det.Kind = KindMCTemplate
	case levelDat:
		det.Kind = KindMCWorld
	case det.DLLManifest != nil:
		det.Kind = KindMCMod
		if len(dllEntries) == 0 {
			det.Warnings = append(det.Warnings, "mod manifest present but the archive contains no DLL")
		}
	case nestedPacks > 0 || packManifests > 1:
		det.Kind = KindMCAddon
	case packManifests == 1:
		det.Kind = KindMCPack
	case len(dllEntries) > 0 && det.Manifest == nil:
		// A zip whose payload is a DLL is a native mod missing its
		// manifest; the import flow can ask for the manifest form.
		det.Kind = KindMCMod
		det.Warnings = append(det.Warnings, "archive contains a DLL but no mod manifest.json")
	case det.HasMaterials:
		det.Kind = KindShaderZip
	default:
		det.Kind = KindUnknown
	}
	det.warnExtensionMismatch()
	return det, nil
}

// warnExtensionMismatch notes when a known import extension disagrees with
// the sniffed kind, e.g. a .mcworld file that is really a pack.
func (d *Detection) warnExtensionMismatch() {
	byExt := map[string]Kind{
		"mcpack": KindMCPack, "mcaddon": KindMCAddon, "mcworld": KindMCWorld,
		"mctemplate": KindMCTemplate, "mcmod": KindMCMod, "dll": KindDLL,
	}
	want, known := byExt[d.Extension]
	if known && want != d.Kind {
		d.Warnings = append(d.Warnings,
			fmt.Sprintf("extension .%s suggests %s but content is %s", d.Extension, want, d.Kind))
	}
}

func extensionOf(name string) string {
	base := path.Base(strings.ReplaceAll(name, "\\", "/"))
	if i := strings.LastIndexByte(base, '.'); i > 0 {
		return strings.ToLower(base[i+1:])
	}
	return ""
}

// depth counts path segments: "level.dat" is 1, "world/level.dat" is 2.
func depth(name string) int {
	return strings.Count(strings.Trim(name, "/"), "/") + 1
}

func isUnsafeEntryPath(name string) bool {
	if strings.HasPrefix(name, "/") {
		return true
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == ".." {
			return true
		}
	}
	// Windows drive-absolute entry such as "C:/evil".
	return len(name) >= 2 && name[1] == ':' &&
		((name[0] >= 'a' && name[0] <= 'z') || (name[0] >= 'A' && name[0] <= 'Z'))
}

func readZipEntry(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("entry larger than %d bytes", limit)
	}
	return data, nil
}

// flexVersion accepts [1,2,3] or "1.2.3" and normalizes to "1.2.3".
type flexVersion string

func (v *flexVersion) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || string(data) == "null" {
		*v = ""
		return nil
	}
	if data[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*v = flexVersion(s)
		return nil
	}
	var parts []int
	if err := json.Unmarshal(data, &parts); err != nil {
		return err
	}
	strs := make([]string, len(parts))
	for i, p := range parts {
		strs[i] = fmt.Sprint(p)
	}
	*v = flexVersion(strings.Join(strs, "."))
	return nil
}

type rawPackManifest struct {
	FormatVersion int `json:"format_version"`
	Header        struct {
		Name             string      `json:"name"`
		Description      string      `json:"description"`
		UUID             string      `json:"uuid"`
		Version          flexVersion `json:"version"`
		MinEngineVersion flexVersion `json:"min_engine_version"`
	} `json:"header"`
	Modules []struct {
		Type    string      `json:"type"`
		UUID    string      `json:"uuid"`
		Version flexVersion `json:"version"`
	} `json:"modules"`
}

// parsePackManifest recognizes a Bedrock pack manifest: it must carry a
// header object and at least one module.
func parsePackManifest(data []byte) (*Manifest, bool) {
	var raw rawPackManifest
	if err := json.Unmarshal(stripJSONComments(data), &raw); err != nil {
		return nil, false
	}
	if len(raw.Modules) == 0 || (raw.Header.Name == "" && raw.Header.UUID == "") {
		return nil, false
	}
	m := &Manifest{
		FormatVersion: raw.FormatVersion,
		Header: ManifestHeader{
			Name: raw.Header.Name, Description: raw.Header.Description,
			UUID: raw.Header.UUID, Version: string(raw.Header.Version),
			MinEngineVersion: string(raw.Header.MinEngineVersion),
		},
	}
	for _, mod := range raw.Modules {
		m.Modules = append(m.Modules, ManifestModule{
			Type: mod.Type, UUID: mod.UUID, Version: string(mod.Version),
		})
	}
	return m, true
}

// stripJSONComments removes // and /* */ comments outside strings; pack
// manifests in the wild frequently contain them.
func stripJSONComments(data []byte) []byte {
	out := make([]byte, 0, len(data))
	inString := false
	escaped := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inString {
			out = append(out, c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out = append(out, c)
			continue
		}
		if c == '/' && i+1 < len(data) && data[i+1] == '/' {
			for i < len(data) && data[i] != '\n' {
				i++
			}
			i-- // keep the newline
			continue
		}
		if c == '/' && i+1 < len(data) && data[i+1] == '*' {
			i += 2
			for i+1 < len(data) && !(data[i] == '*' && data[i+1] == '/') {
				i++
			}
			i++ // land on '/', loop step moves past it
			continue
		}
		out = append(out, c)
	}
	return out
}
