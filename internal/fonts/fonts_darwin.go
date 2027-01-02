//go:build darwin

package fonts

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/image/font/sfnt"
)

func addMacOSFontFromBuffer(buf *sfnt.Buffer, f *sfnt.Font, allMap map[string]string, faSet, enSet, codeSet map[string]bool) {
	if f == nil {
		return
	}
	fam, err := f.Name(buf, sfnt.NameIDTypographicFamily)
	if err != nil || strings.TrimSpace(fam) == "" {
		fam, err = f.Name(buf, sfnt.NameIDFamily)
	}
	fam = strings.TrimSpace(fam)
	if err != nil || fam == "" || strings.HasPrefix(fam, ".") {
		return
	}
	key := strings.ToLower(fam)
	if _, ok := allMap[key]; !ok {
		allMap[key] = fam
	}
	canonical := allMap[key]
	if isLikelyPersianFont(key) {
		faSet[canonical] = true
	} else if idx, gErr := f.GlyphIndex(buf, 'س'); gErr == nil && idx != 0 {
		faSet[canonical] = true
	}
	if idx, gErr := f.GlyphIndex(buf, 'A'); gErr == nil && idx != 0 {
		enSet[canonical] = true
	}
	if isLikelyCodeFont(key) {
		codeSet[canonical] = true
	}
}

// List enumerates installed macOS system and user fonts by scanning standard Font directories in Pure Go.
func List() Result {
	res := Result{
		All:     []string{},
		FA:      []string{},
		EN:      []string{},
		Code:    []string{},
		Weights: map[string][]int{},
	}
	home, _ := os.UserHomeDir()
	dirs := []string{
		"/System/Library/Fonts",
		"/System/Library/Fonts/Supplemental",
		"/Library/Fonts",
	}
	if home != "" {
		dirs = append(dirs, filepath.Join(home, "Library", "Fonts"))
	}
	allMap := map[string]string{}
	faSet := map[string]bool{}
	enSet := map[string]bool{}
	codeSet := map[string]bool{}
	var buf sfnt.Buffer

	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			low := strings.ToLower(ent.Name())
			if !strings.HasSuffix(low, ".ttf") && !strings.HasSuffix(low, ".otf") && !strings.HasSuffix(low, ".ttc") {
				continue
			}
			raw, rErr := os.ReadFile(filepath.Join(dir, ent.Name()))
			if rErr != nil || len(raw) == 0 || len(raw) > 32*1024*1024 {
				continue
			}
			if strings.HasSuffix(low, ".ttc") {
				if col, cErr := sfnt.ParseCollection(raw); cErr == nil {
					limit := col.NumFonts()
					if limit > 8 {
						limit = 8
					}
					for i := 0; i < limit; i++ {
						if f, fErr := col.Font(i); fErr == nil {
							addMacOSFontFromBuffer(&buf, f, allMap, faSet, enSet, codeSet)
						}
					}
				}
				continue
			}
			if f, fErr := sfnt.Parse(raw); fErr == nil {
				addMacOSFontFromBuffer(&buf, f, allMap, faSet, enSet, codeSet)
			}
		}
	}

	for _, v := range allMap {
		res.All = append(res.All, v)
	}
	for v := range faSet {
		res.FA = append(res.FA, v)
	}
	for v := range enSet {
		res.EN = append(res.EN, v)
	}
	for v := range codeSet {
		res.Code = append(res.Code, v)
	}
	slices.Sort(res.All)
	slices.Sort(res.FA)
	slices.Sort(res.EN)
	slices.Sort(res.Code)
	return res
}
