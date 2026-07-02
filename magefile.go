//go:build mage
// +build mage

package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

const (
	defaultPortraitSource = `F:\games\tpe\Assets\Sides`
	defaultPortraitDest   = `static\tpe\portraits`
	defaultSpellIconDest  = `static\tpe\spell`
	defaultTpeRoot        = `F:\games\tpe`
	defaultTpeExeName     = `The Protectors.exe`
	spellUnlockCostCount  = 150
	spellUnlockAnchorSize = 15
	heroRaceSkillSets     = 16
	heroClassSkillSets    = 34
	heroSkillsPerSet      = 5
)

var spellLineRE = regexp.MustCompile(`^\[([^\]]+)\]\s*(.*)$`)
var spellIconFileRE = regexp.MustCompile(`^(\d+)\.bmp$`)
var spellIconWebPFileRE = regexp.MustCompile(`^(\d+)\.webp$`)

var spellUnlockCostSignature = []int{
	1, 1, 2, 2, 3, 2, 5, 4, 8, 7,
	1, 2, 2, 3, 1, 4, 4, 2, 5, 8,
	1, 2, 2, 3, 1, 2, 4, 4, 5, 6,
	1, 1, 2, 1, 2, 5, 3, 3, 5, 7,
	1, 1, 2, 1, 1, 3, 3, 1, 4, 7,
	1, 1, 1, 1, 3, 4, 3, 5, 4, 8,
	3, 2, 1, 1, 3, 3, 2, 4, 8, 4,
	3, 2, 2, 5, 2, 3, 5, 4, 4, 8,
	1, 2, 1, 3, 3, 2, 4, 4, 4, 8,
	1, 2, 3, 3, 2, 1, 4, 3, 5, 8,
	1, 2, 1, 2, 3, 3, 2, 8, 4, 5,
	1, 1, 2, 3, 1, 3, 5, 4, 5, 7,
	1, 1, 2, 2, 2, 2, 3, 1, 1, 1,
	1, 2, 2, 3, 3, 1, 2, 6, 4, 8,
	2, 1, 4, 2, 1, 3, 1, 3, 4, 8,
}

type statRecord struct {
	Code       string
	Name       string
	IsBuilding bool
	Combat     int
	Speed      int
	Resistance int
	Hits       int
	View       int
	Damage     int
	DamageType int
	Range      int
	Armor      [7]int
}

type cardData struct {
	Code       string `json:"code"`
	Name       string `json:"name,omitempty"`
	Kind       string `json:"kind"`
	Combat     string `json:"combat"`
	Speed      string `json:"speed,omitempty"`
	HP         string `json:"hp"`
	Resistance string `json:"resistance"`
	View       string `json:"view"`
	Range      string `json:"range"`
	Max        string `json:"max"`
	Type       string `json:"type"`
	Resists    string `json:"resists"`
}

type spellDataFile struct {
	Spheres          []spellSphereData `json:"spheres"`
	Spells           []spellData       `json:"spells"`
	Dialogues        map[string]string `json:"dialogues,omitempty"`
	Hotkeys          map[string]string `json:"hotkeys,omitempty"`
	UnlockCostSource string            `json:"unlockCostSource,omitempty"`
	UnlockCostOffset int               `json:"unlockCostOffset,omitempty"`
	UnlockCostMatch  string            `json:"unlockCostMatch,omitempty"`
}

type tpeVersionData struct {
	Raw     string `json:"raw"`
	Display string `json:"display"`
	Source  string `json:"source"`
}

type spellUnlockDataFile struct {
	Source  string                        `json:"source"`
	Offset  int                           `json:"offset"`
	Match   string                        `json:"match"`
	Spheres map[int]spellSphereUnlockData `json:"spheres"`
}

type spellSphereUnlockData struct {
	Name    string             `json:"name"`
	Races   []spellUnlockEntry `json:"races,omitempty"`
	Classes []spellUnlockEntry `json:"classes,omitempty"`
}

type spellUnlockEntry struct {
	Name        string `json:"name"`
	AvailableAt int    `json:"availableAt"`
}

type heroSkillEntry struct {
	Skill       int
	AvailableAt int
	Level       int
}

type factionDataFile map[string]factionData

type factionData struct {
	Slug      string            `json:"slug"`
	Name      string            `json:"name"`
	Race      string            `json:"race"`
	Source    string            `json:"source"`
	Units     []factionItemData `json:"units"`
	Buildings []factionItemData `json:"buildings"`
}

type factionItemData struct {
	Code   string `json:"code"`
	Source string `json:"source,omitempty"`
}

type spellSphereData struct {
	Index    int    `json:"index"`
	Name     string `json:"name"`
	Singular string `json:"singular,omitempty"`
}

type spellData struct {
	Index         int               `json:"index"`
	Name          string            `json:"name"`
	Description   string            `json:"description,omitempty"`
	SphereIndex   int               `json:"sphereIndex"`
	Sphere        string            `json:"sphere,omitempty"`
	Slot          int               `json:"slot"`
	Tier          string            `json:"tier,omitempty"`
	Icon          string            `json:"icon"`
	APCost        int               `json:"apCost,omitempty"`
	ManaCost      string            `json:"manaCost,omitempty"`
	ResourceCost  string            `json:"resourceCost,omitempty"`
	Specs         []string          `json:"specs,omitempty"`
	Effects       map[string]string `json:"effects,omitempty"`
	HasSpellImage bool              `json:"hasSpellImage,omitempty"`
}

// CopyPortraits copies TPE portrait *_base.webp files into static/tpe/portraits with lowercase names.
func CopyPortraits() error {
	sourceRoot := envOrDefault("TPE_SIDES_DIR", defaultPortraitSource)
	destRoot := envOrDefault("TPE_PORTRAITS_DIR", defaultPortraitDest)

	if info, err := os.Stat(sourceRoot); err != nil {
		return fmt.Errorf("source %q: %w", sourceRoot, err)
	} else if !info.IsDir() {
		return fmt.Errorf("source %q is not a directory", sourceRoot)
	}

	if err := os.MkdirAll(destRoot, 0755); err != nil {
		return fmt.Errorf("create destination %q: %w", destRoot, err)
	}

	var copied int
	targetCounts := map[string]int{}

	err := filepath.WalkDir(sourceRoot, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}

		name := entry.Name()
		if !strings.HasSuffix(strings.ToLower(name), "_base.webp") {
			return nil
		}

		parent := filepath.Base(filepath.Dir(path))
		if !strings.HasSuffix(strings.ToLower(parent), ".web") {
			return nil
		}

		targetName := strings.ToLower(name)
		targetCounts[targetName]++

		targetPath := filepath.Join(destRoot, targetName)
		if err := copyFile(path, targetPath); err != nil {
			return err
		}

		copied++
		return nil
	})
	if err != nil {
		return fmt.Errorf("copy portraits: %w", err)
	}

	duplicates := 0
	for _, count := range targetCounts {
		if count > 1 {
			duplicates++
		}
	}

	total, err := countFiles(destRoot, "_base.webp")
	if err != nil {
		return err
	}

	fmt.Printf("Duplicate lowercase target filenames found: %d\n", duplicates)
	fmt.Printf("Copied %d source files to lowercase names in %s\n", copied, destRoot)
	fmt.Printf("Destination total *_base.webp files: %d\n", total)
	return nil
}

// Copy copies TPE portrait assets into static/tpe/portraits.
func Copy() error {
	return CopyPortraits()
}

// Update copies portraits and writes decoded TPE card stats for Hugo data rendering.
func Update() error {
	if err := CopyPortraits(); err != nil {
		return err
	}

	sidesRoot := envOrDefault("TPE_SIDES_DIR", defaultPortraitSource)
	tpeRoot := envOrDefault("TPE_ROOT", defaultTpeRoot)

	spellIconCount, err := writeSpellIcons(tpeRoot)
	if err != nil {
		return err
	}

	records, err := loadStatRecords(sidesRoot)
	if err != nil {
		return err
	}

	if err := writeCardData(filepath.Join("data", "tpe", "cards.json"), records); err != nil {
		return err
	}

	factions, err := loadFactionData(tpeRoot, sidesRoot, records)
	if err != nil {
		return err
	}
	if err := writeJSON(filepath.Join("data", "tpe", "factions.json"), factions); err != nil {
		return err
	}

	spells, err := loadSpellData(tpeRoot)
	if err != nil {
		return err
	}
	if err := writeJSON(filepath.Join("data", "tpe", "spells.json"), spells); err != nil {
		return err
	}

	spellUnlocks, err := loadSpellTreeUnlockData(tpeRoot, spells.Spheres)
	if err != nil {
		return err
	}
	if err := writeJSON(filepath.Join("data", "tpe", "spell_unlocks.json"), spellUnlocks); err != nil {
		return err
	}

	version, err := loadTpeVersion(tpeRoot)
	if err != nil {
		return err
	}
	if err := writeJSON(filepath.Join("data", "tpe", "version.json"), version); err != nil {
		return err
	}

	fmt.Printf("Loaded %d decoded stat records\n", len(records))
	fmt.Printf("Wrote %d spell icons to %s\n", spellIconCount, defaultSpellIconDest)
	fmt.Printf("Wrote Hugo card data to data\\tpe\\cards.json\n")
	fmt.Printf("Loaded %d TPE factions from %s\n", len(factions), filepath.Join(tpeRoot, "Factions", "factions.xml"))
	fmt.Printf("Wrote Hugo faction data to data\\tpe\\factions.json\n")
	fmt.Printf("Loaded %d spells from %s\n", len(spells.Spells), filepath.Join(tpeRoot, "English", "Spells.txt"))
	if spells.UnlockCostSource != "" {
		fmt.Printf("Loaded spell AP unlock costs from %s at 0x%X using %s\n", spells.UnlockCostSource, spells.UnlockCostOffset, spells.UnlockCostMatch)
	}
	fmt.Printf("Wrote Hugo spell data to data\\tpe\\spells.json\n")
	fmt.Printf("Loaded spell tree unlock data from %s at 0x%X using %s\n", spellUnlocks.Source, spellUnlocks.Offset, spellUnlocks.Match)
	fmt.Printf("Wrote Hugo spell unlock data to data\\tpe\\spell_unlocks.json\n")
	fmt.Printf("Loaded TPE version %s (%s) from %s\n", version.Display, version.Raw, version.Source)
	fmt.Printf("Wrote Hugo version data to data\\tpe\\version.json\n")
	return nil
}

func envOrDefault(key string, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func copyFile(sourcePath string, targetPath string) error {
	source, err := os.Open(sourcePath)
	if err != nil {
		return fmt.Errorf("open source %q: %w", sourcePath, err)
	}
	defer source.Close()

	target, err := os.Create(targetPath)
	if err != nil {
		return fmt.Errorf("create target %q: %w", targetPath, err)
	}

	if _, err := io.Copy(target, source); err != nil {
		_ = target.Close()
		return fmt.Errorf("copy %q to %q: %w", sourcePath, targetPath, err)
	}

	if err := target.Close(); err != nil {
		return fmt.Errorf("close target %q: %w", targetPath, err)
	}
	return nil
}

func countFiles(root string, suffix string) (int, error) {
	var count int
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(entry.Name()), suffix) {
			count++
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("count destination files: %w", err)
	}
	return count, nil
}

func loadStatRecords(sidesRoot string) (map[string]statRecord, error) {
	records := map[string]statRecord{}

	err := filepath.WalkDir(sidesRoot, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}

		name := strings.ToLower(entry.Name())
		if name != "arm.toml" && name != "bui.toml" {
			return nil
		}

		record, err := parseStatTOML(path, name == "bui.toml")
		if err != nil {
			return err
		}
		if record.Code == "" {
			return nil
		}

		records[record.Code] = record
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("load decoded stat records: %w", err)
	}

	return records, nil
}

func writeCardData(path string, records map[string]statRecord) error {
	data := map[string]cardData{}
	for code, record := range records {
		kind := "army"
		if record.IsBuilding {
			kind = "building"
		}
		card := cardData{
			Code:       record.Code,
			Name:       record.Name,
			Kind:       kind,
			Combat:     strconv.Itoa(record.Combat),
			HP:         strconv.Itoa(record.Hits),
			Resistance: strconv.Itoa(record.Resistance),
			View:       strconv.Itoa(record.View),
			Range:      strconv.Itoa(record.Range),
			Max:        emptyIfZero(record.Damage),
			Type:       "",
			Resists:    formatArmor(record.Armor),
		}
		if !record.IsBuilding {
			card.Speed = strconv.Itoa(record.Speed)
		}
		if record.Damage != 0 {
			card.Type = damageTypeName(record.DamageType)
		}
		data[code] = card
	}

	return writeJSON(path, data)
}

func writeJSON(path string, value interface{}) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}

	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("encode JSON data: %w", err)
	}
	encoded = append(encoded, '\n')

	if err := os.WriteFile(path, encoded, 0644); err != nil {
		return fmt.Errorf("write JSON data %q: %w", path, err)
	}
	return nil
}

func writeSpellIcons(tpeRoot string) (int, error) {
	sourceRoot := envOrDefault("TPE_SPELL_ICONS_DIR", filepath.Join(tpeRoot, "Assets", "_SpellIcons.steve"))
	destRoot := envOrDefault("TPE_SPELL_ICONS_DEST", defaultSpellIconDest)

	if info, err := os.Stat(sourceRoot); err != nil {
		return 0, fmt.Errorf("source spell icons %q: %w", sourceRoot, err)
	} else if !info.IsDir() {
		return 0, fmt.Errorf("source spell icons %q is not a directory", sourceRoot)
	}
	if err := os.MkdirAll(destRoot, 0755); err != nil {
		return 0, fmt.Errorf("create spell icon destination %q: %w", destRoot, err)
	}

	entries, err := os.ReadDir(sourceRoot)
	if err != nil {
		return 0, fmt.Errorf("read spell icon source %q: %w", sourceRoot, err)
	}

	count := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		match := spellIconFileRE.FindStringSubmatch(strings.ToLower(entry.Name()))
		if len(match) != 2 {
			continue
		}

		image, err := readBMP(filepath.Join(sourceRoot, entry.Name()))
		if err != nil {
			return 0, err
		}
		targetPath := filepath.Join(destRoot, match[1]+".png")
		target, err := os.Create(targetPath)
		if err != nil {
			return 0, fmt.Errorf("create spell icon %q: %w", targetPath, err)
		}
		if err := png.Encode(target, image); err != nil {
			_ = target.Close()
			return 0, fmt.Errorf("encode spell icon %q: %w", targetPath, err)
		}
		if err := target.Close(); err != nil {
			return 0, fmt.Errorf("close spell icon %q: %w", targetPath, err)
		}
		count++
	}
	return count, nil
}

func readBMP(path string) (image.Image, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read BMP %q: %w", path, err)
	}
	if len(data) < 54 || string(data[:2]) != "BM" {
		return nil, fmt.Errorf("read BMP %q: invalid BMP header", path)
	}

	pixelOffset := int(le32(data[10:14]))
	dibSize := int(le32(data[14:18]))
	if dibSize < 40 || len(data) < 14+dibSize {
		return nil, fmt.Errorf("read BMP %q: unsupported DIB header size %d", path, dibSize)
	}

	width := int(int32(le32(data[18:22])))
	heightValue := int(int32(le32(data[22:26])))
	planes := int(le16(data[26:28]))
	bitsPerPixel := int(le16(data[28:30]))
	compression := le32(data[30:34])
	if width <= 0 || heightValue == 0 || planes != 1 || compression != 0 {
		return nil, fmt.Errorf("read BMP %q: unsupported BMP dimensions/format", path)
	}

	topDown := heightValue < 0
	height := heightValue
	if height < 0 {
		height = -height
	}

	img := image.NewRGBA(image.Rect(0, 0, width, height))
	switch bitsPerPixel {
	case 8:
		if err := decodeBMP8(data, pixelOffset, width, height, topDown, img); err != nil {
			return nil, fmt.Errorf("read BMP %q: %w", path, err)
		}
	case 24:
		if err := decodeBMP24(data, pixelOffset, width, height, topDown, img); err != nil {
			return nil, fmt.Errorf("read BMP %q: %w", path, err)
		}
	case 32:
		if err := decodeBMP32(data, pixelOffset, width, height, topDown, img); err != nil {
			return nil, fmt.Errorf("read BMP %q: %w", path, err)
		}
	default:
		return nil, fmt.Errorf("read BMP %q: unsupported %d-bit BMP", path, bitsPerPixel)
	}
	return img, nil
}

func decodeBMP8(data []byte, pixelOffset int, width int, height int, topDown bool, img *image.RGBA) error {
	paletteEntries := (pixelOffset - 54) / 4
	if paletteEntries <= 0 {
		return fmt.Errorf("missing BMP palette")
	}
	palette := make([]color.RGBA, paletteEntries)
	for i := 0; i < paletteEntries; i++ {
		offset := 54 + i*4
		if offset+4 > len(data) {
			return fmt.Errorf("truncated BMP palette")
		}
		palette[i] = color.RGBA{R: data[offset+2], G: data[offset+1], B: data[offset], A: 255}
	}

	stride := ((width + 3) / 4) * 4
	for y := 0; y < height; y++ {
		sourceY := bmpSourceY(y, height, topDown)
		row := pixelOffset + sourceY*stride
		if row+width > len(data) {
			return fmt.Errorf("truncated BMP pixel data")
		}
		for x := 0; x < width; x++ {
			index := int(data[row+x])
			if index >= len(palette) {
				return fmt.Errorf("palette index %d out of range", index)
			}
			img.SetRGBA(x, y, palette[index])
		}
	}
	return nil
}

func decodeBMP24(data []byte, pixelOffset int, width int, height int, topDown bool, img *image.RGBA) error {
	stride := ((width*3 + 3) / 4) * 4
	for y := 0; y < height; y++ {
		sourceY := bmpSourceY(y, height, topDown)
		row := pixelOffset + sourceY*stride
		if row+width*3 > len(data) {
			return fmt.Errorf("truncated BMP pixel data")
		}
		for x := 0; x < width; x++ {
			offset := row + x*3
			img.SetRGBA(x, y, color.RGBA{R: data[offset+2], G: data[offset+1], B: data[offset], A: 255})
		}
	}
	return nil
}

func decodeBMP32(data []byte, pixelOffset int, width int, height int, topDown bool, img *image.RGBA) error {
	stride := width * 4
	for y := 0; y < height; y++ {
		sourceY := bmpSourceY(y, height, topDown)
		row := pixelOffset + sourceY*stride
		if row+width*4 > len(data) {
			return fmt.Errorf("truncated BMP pixel data")
		}
		for x := 0; x < width; x++ {
			offset := row + x*4
			alpha := data[offset+3]
			if alpha == 0 {
				alpha = 255
			}
			img.SetRGBA(x, y, color.RGBA{R: data[offset+2], G: data[offset+1], B: data[offset], A: alpha})
		}
	}
	return nil
}

func bmpSourceY(y int, height int, topDown bool) int {
	if topDown {
		return y
	}
	return height - 1 - y
}

func le16(data []byte) uint16 {
	return uint16(data[0]) | uint16(data[1])<<8
}

func le32(data []byte) uint32 {
	return uint32(data[0]) | uint32(data[1])<<8 | uint32(data[2])<<16 | uint32(data[3])<<24
}

func loadFactionData(tpeRoot string, sidesRoot string, records map[string]statRecord) (factionDataFile, error) {
	indexPath := filepath.Join(tpeRoot, "Factions", "factions.xml")
	indexData, err := os.ReadFile(indexPath)
	if err != nil {
		return nil, fmt.Errorf("read faction index %q: %w", indexPath, err)
	}

	var index factionIndexXML
	if err := xml.Unmarshal(indexData, &index); err != nil {
		return nil, fmt.Errorf("parse faction index %q: %w", indexPath, err)
	}

	pageSlugs, err := loadFactionPageSlugs(filepath.Join("content", "posts", "wbc3", "tpe", "faction"))
	if err != nil {
		return nil, err
	}

	out := factionDataFile{}
	for _, rawPath := range index.Paths {
		factionPath := filepath.Clean(filepath.Join(tpeRoot, filepath.FromSlash(strings.TrimPrefix(rawPath, "./"))))
		faction, err := parseFactionXML(factionPath)
		if err != nil {
			return nil, err
		}
		slug := matchFactionSlug(faction.Name, factionPath, pageSlugs)
		if slug == "" {
			continue
		}

		unitCodes := map[string]string{}
		buildingCodes := map[string]string{}
		addRaceSideCodes(sidesRoot, faction.Race, records, unitCodes, buildingCodes)
		for code, source := range faction.Codes {
			record, ok := records[code]
			if !ok {
				continue
			}
			if record.IsBuilding {
				buildingCodes[code] = source
			} else {
				unitCodes[code] = source
			}
		}

		out[slug] = factionData{
			Slug:      slug,
			Name:      faction.Name,
			Race:      faction.Race,
			Source:    factionPath,
			Units:     factionItems(unitCodes),
			Buildings: factionItems(buildingCodes),
		}
	}

	return out, nil
}

type factionIndexXML struct {
	Paths []string `xml:"faction"`
}

type parsedFactionXML struct {
	Race  string
	Name  string
	Codes map[string]string
}

func parseFactionXML(path string) (parsedFactionXML, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return parsedFactionXML{}, fmt.Errorf("read faction xml %q: %w", path, err)
	}

	decoder := xml.NewDecoder(bytes.NewReader(stripXMLComments(data)))
	faction := parsedFactionXML{Codes: map[string]string{}}
	var currentItems []string
	var currentMod string
	var inItem bool
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return parsedFactionXML{}, fmt.Errorf("parse faction xml %q: %w", path, err)
		}

		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "race":
				var value string
				if err := decoder.DecodeElement(&value, &t); err != nil {
					return parsedFactionXML{}, fmt.Errorf("parse race in %q: %w", path, err)
				}
				faction.Race = strings.TrimSpace(value)
			case "name":
				var value string
				if err := decoder.DecodeElement(&value, &t); err != nil {
					return parsedFactionXML{}, fmt.Errorf("parse name in %q: %w", path, err)
				}
				faction.Name = strings.TrimSpace(value)
			case "mod_single", "mod_multi":
				currentItems = nil
				currentMod = t.Name.Local
			case "item":
				if code := upperAttr(t, "code"); code != "" {
					currentItems = append(currentItems, code)
				}
				inItem = true
			case "stat":
				name := attr(t, "name")
				value := upperAttr(t, "value")
				switch name {
				case "Is Registered":
					if strings.EqualFold(attr(t, "value"), "true") {
						for _, code := range currentItems {
							faction.Codes[code] = "registered"
						}
					}
				case "Production Code", "Construction Code":
					if value != "" && value != "0" {
						faction.Codes[value] = strings.TrimSuffix(strings.TrimPrefix(currentMod, "mod_"), "")
					}
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "mod_single", "mod_multi":
				currentItems = nil
				currentMod = ""
			case "item":
				inItem = false
			}
			_ = inItem
		}
	}

	if faction.Name == "" || faction.Race == "" {
		return parsedFactionXML{}, fmt.Errorf("faction xml %q did not include race and name", path)
	}
	return faction, nil
}

func stripXMLComments(data []byte) []byte {
	var out []byte
	for len(data) > 0 {
		start := bytes.Index(data, []byte("<!--"))
		if start < 0 {
			out = append(out, data...)
			break
		}
		out = append(out, data[:start]...)
		data = data[start+4:]
		end := bytes.Index(data, []byte("-->"))
		if end < 0 {
			break
		}
		data = data[end+3:]
	}
	return out
}

func loadFactionPageSlugs(root string) (map[string]string, error) {
	slugs := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".md") {
			return nil
		}
		slug := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		title := slug
		data, err := os.ReadFile(path)
		if err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "title:") {
					title = strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "title:")), `"`)
					break
				}
			}
		}
		slugs[normalizeFactionName(title)] = slug
		slugs[normalizeFactionName(slug)] = slug
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("load faction page slugs: %w", err)
	}
	return slugs, nil
}

func matchFactionSlug(name string, path string, pageSlugs map[string]string) string {
	normalizedName := normalizeFactionName(name)
	for normalizedPage, slug := range pageSlugs {
		if normalizedPage == normalizedName ||
			strings.Contains(normalizedPage, normalizedName) {
			return slug
		}
	}

	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	base = normalizeFactionName(base)
	if slug, ok := pageSlugs[base]; ok {
		return slug
	}
	return ""
}

func normalizeFactionName(value string) string {
	value = strings.ToLower(value)
	value = strings.TrimPrefix(value, "tpe faction ")
	var builder strings.Builder
	for _, r := range value {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			builder.WriteRune(r)
		}
	}
	return builder.String()
}

func addRaceSideCodes(sidesRoot string, race string, records map[string]statRecord, unitCodes map[string]string, buildingCodes map[string]string) {
	dirName := map[string]string{
		"Barbarian":   "_Barbarians.steve",
		"Daemon":      "_Daemons.steve",
		"DarkDwarf":   "_DarkDwarves.steve",
		"DarkElf":     "_DarkElves.steve",
		"Dwarf":       "_Dwarves.steve",
		"Empire":      "_Empire.steve",
		"Fey":         "_Fey.steve",
		"HighElf":     "_HighElves.steve",
		"Knight":      "_Knights.steve",
		"Minotaur":    "_Minotaurs.steve",
		"Orc":         "_Orcs.steve",
		"Plaguelords": "_PlagueLords.steve",
		"Ssrathi":     "_Ssrathi.steve",
		"Swarm":       "_Swarm.steve",
		"Undead":      "_Undead.steve",
		"WoodElf":     "_WoodElves.steve",
	}[race]
	if dirName == "" {
		dirName = "_" + race + ".steve"
	}
	dir := filepath.Join(sidesRoot, dirName)
	_ = filepath.WalkDir(dir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return nil
		}
		name := strings.ToLower(entry.Name())
		if name != "arm.toml" && name != "bui.toml" {
			return nil
		}
		code := strings.ToUpper(filepath.Base(filepath.Dir(path)))
		record, ok := records[code]
		if !ok {
			return nil
		}
		if record.IsBuilding {
			buildingCodes[code] = "race"
		} else {
			unitCodes[code] = "race"
		}
		return nil
	})
}

func factionItems(codes map[string]string) []factionItemData {
	keys := make([]string, 0, len(codes))
	for code := range codes {
		keys = append(keys, code)
	}
	sortStrings(keys)

	items := make([]factionItemData, 0, len(keys))
	for _, code := range keys {
		items = append(items, factionItemData{Code: code, Source: codes[code]})
	}
	return items
}

func attr(element xml.StartElement, name string) string {
	for _, attr := range element.Attr {
		if attr.Name.Local == name {
			return strings.TrimSpace(attr.Value)
		}
	}
	return ""
}

func upperAttr(element xml.StartElement, name string) string {
	return strings.ToUpper(attr(element, name))
}

func loadSpellData(tpeRoot string) (spellDataFile, error) {
	path := filepath.Join(tpeRoot, "English", "Spells.txt")
	data, err := os.ReadFile(path)
	if err != nil {
		return spellDataFile{}, fmt.Errorf("read spell text %q: %w", path, err)
	}

	unlockCosts, unlockMatch, err := loadSpellUnlockCosts(tpeRoot)
	if err != nil {
		return spellDataFile{}, err
	}

	sphereNames := map[int]string{}
	sphereSingular := map[int]string{}
	spellsByIndex := map[int]*spellData{}
	dialogues := map[string]string{}
	hotkeys := map[string]string{}

	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}

		match := spellLineRE.FindStringSubmatch(line)
		if len(match) != 3 {
			continue
		}

		tag := match[1]
		value := strings.TrimSpace(match[2])
		switch {
		case strings.HasPrefix(tag, "SPELL_NAME_PLURAL_"):
			if number, ok := tagSuffixInt(tag, "SPELL_NAME_PLURAL_"); ok {
				sphereNames[number] = value
			}
		case strings.HasPrefix(tag, "SPELL_NAME_SINGULAR_"):
			if number, ok := tagSuffixInt(tag, "SPELL_NAME_SINGULAR_"); ok {
				sphereSingular[number] = value
			}
		case strings.HasPrefix(tag, "SPELL_NAME_"):
			if number, ok := tagSuffixInt(tag, "SPELL_NAME_"); ok {
				spell := spellRecordFor(spellsByIndex, number)
				spell.Name = value
			}
		case strings.HasPrefix(tag, "SPELL_DESC_"):
			if number, ok := tagSuffixInt(tag, "SPELL_DESC_"); ok {
				spell := spellRecordFor(spellsByIndex, number)
				spell.Description = value
			}
		case strings.HasPrefix(tag, "SPELL_COST_"):
			if number, ok := tagSuffixInt(tag, "SPELL_COST_"); ok {
				spell := spellRecordFor(spellsByIndex, number)
				spell.ManaCost = value
			}
		case strings.HasPrefix(tag, "SPELL_RESC_"):
			if number, ok := tagSuffixInt(tag, "SPELL_RESC_"); ok {
				spell := spellRecordFor(spellsByIndex, number)
				spell.ResourceCost = value
			}
		case strings.HasPrefix(tag, "SPELL_SPEC_"):
			if spellIndex, specIndex, ok := spellSpecTag(tag); ok {
				spell := spellRecordFor(spellsByIndex, spellIndex)
				spell.Specs = append(spell.Specs, fmt.Sprintf("%02d: %s", specIndex, value))
			}
		case strings.HasPrefix(tag, "SPELL_EFFECT_CAST_"):
			if number, ok := tagSuffixInt(tag, "SPELL_EFFECT_CAST_"); ok {
				spell := spellRecordFor(spellsByIndex, number)
				if spell.Effects == nil {
					spell.Effects = map[string]string{}
				}
				spell.Effects["cast"] = value
			}
		case strings.HasPrefix(tag, "SPELL_EFFECT_PERS_"):
			if number, ok := tagSuffixInt(tag, "SPELL_EFFECT_PERS_"); ok {
				spell := spellRecordFor(spellsByIndex, number)
				if spell.Effects == nil {
					spell.Effects = map[string]string{}
				}
				spell.Effects["persistent"] = value
			}
		case strings.HasPrefix(tag, "SPELL_EFFECT_TARG_"):
			if number, ok := tagSuffixInt(tag, "SPELL_EFFECT_TARG_"); ok {
				spell := spellRecordFor(spellsByIndex, number)
				if spell.Effects == nil {
					spell.Effects = map[string]string{}
				}
				spell.Effects["target"] = value
			}
		case strings.HasPrefix(tag, "SPELL_DLG_TEXT_"):
			dialogues[strings.TrimPrefix(tag, "SPELL_DLG_TEXT_")] = value
		case strings.HasPrefix(tag, "SPELL_HOTKEY_TEXT_"):
			hotkeys[strings.TrimPrefix(tag, "SPELL_HOTKEY_TEXT_")] = value
		}
	}

	var sphereIndexes []int
	for index := range sphereNames {
		sphereIndexes = append(sphereIndexes, index)
	}
	sortInts(sphereIndexes)

	spheres := make([]spellSphereData, 0, len(sphereIndexes))
	for _, index := range sphereIndexes {
		spheres = append(spheres, spellSphereData{
			Index:    index,
			Name:     sphereNames[index],
			Singular: sphereSingular[index],
		})
	}

	var spellIndexes []int
	for index, spell := range spellsByIndex {
		if spell.Name != "" {
			spellIndexes = append(spellIndexes, index)
		}
	}
	sortInts(spellIndexes)

	iconRoot := filepath.Join("static", "tpe", "spell")
	spells := make([]spellData, 0, len(spellIndexes))
	for _, index := range spellIndexes {
		spell := *spellsByIndex[index]
		iconExt := spellIconExtension(iconRoot, index)
		if iconExt != "" {
			spell.Icon = fmt.Sprintf("/tpe/spell/%d%s", index, iconExt)
			spell.HasSpellImage = true
		} else {
			spell.Icon = fmt.Sprintf("/tpe/spell/%d.png", index)
		}
		if index < len(sphereNames)*10 {
			spell.SphereIndex = index / 10
			spell.Sphere = sphereNames[spell.SphereIndex]
			spell.Slot = index % 10
			spell.Tier = spellTier(spell.Slot)
			if index < len(unlockCosts) {
				spell.APCost = unlockCosts[index]
			}
		} else {
			spell.SphereIndex = -1
		}
		spells = append(spells, spell)
	}

	return spellDataFile{
		Spheres:          spheres,
		Spells:           spells,
		Dialogues:        dialogues,
		Hotkeys:          hotkeys,
		UnlockCostSource: unlockMatch.Source,
		UnlockCostOffset: unlockMatch.Offset,
		UnlockCostMatch:  unlockMatch.Method,
	}, nil
}

type spellUnlockCostMatch struct {
	Source string
	Offset int
	Method string
}

func loadSpellUnlockCosts(tpeRoot string) ([]int, spellUnlockCostMatch, error) {
	exePath := envOrDefault("TPE_EXE", filepath.Join(tpeRoot, defaultTpeExeName))
	data, err := os.ReadFile(exePath)
	if err != nil {
		return nil, spellUnlockCostMatch{}, fmt.Errorf("read TPE exe %q for spell AP unlock costs: %w", exePath, err)
	}

	fullPattern := encodeUint16LE(spellUnlockCostSignature)
	fullMatches := findAllBytes(data, fullPattern)
	if len(fullMatches) == 1 {
		offset := fullMatches[0]
		values, err := decodeSpellUnlockCosts(data, offset)
		if err != nil {
			return nil, spellUnlockCostMatch{}, err
		}
		return values, spellUnlockCostMatch{Source: exePath, Offset: offset, Method: "full table"}, nil
	}
	if len(fullMatches) > 1 {
		return nil, spellUnlockCostMatch{}, fmt.Errorf("spell AP unlock cost full-table signature matched %d locations in %q", len(fullMatches), exePath)
	}

	candidates := map[int]string{}
	for anchorIndex := 0; anchorIndex <= len(spellUnlockCostSignature)-spellUnlockAnchorSize; anchorIndex++ {
		anchor := spellUnlockCostSignature[anchorIndex : anchorIndex+spellUnlockAnchorSize]
		pattern := encodeUint16LE(anchor)
		for _, matchOffset := range findAllBytes(data, pattern) {
			tableOffset := matchOffset - anchorIndex*2
			if _, ok := candidates[tableOffset]; ok {
				continue
			}
			if _, err := decodeSpellUnlockCosts(data, tableOffset); err != nil {
				continue
			}
			candidates[tableOffset] = fmt.Sprintf("%d-value anchor at spell index %d", spellUnlockAnchorSize, anchorIndex)
		}
	}

	if len(candidates) == 0 {
		return nil, spellUnlockCostMatch{}, fmt.Errorf("spell AP unlock cost table was not found in %q using full or %d-value anchor signatures", exePath, spellUnlockAnchorSize)
	}
	if len(candidates) > 1 {
		offsets := make([]int, 0, len(candidates))
		for offset := range candidates {
			offsets = append(offsets, offset)
		}
		sortInts(offsets)
		parts := make([]string, 0, len(offsets))
		for _, offset := range offsets {
			parts = append(parts, fmt.Sprintf("0x%X (%s)", offset, candidates[offset]))
		}
		return nil, spellUnlockCostMatch{}, fmt.Errorf("spell AP unlock cost anchors matched multiple candidate tables in %q: %s", exePath, strings.Join(parts, ", "))
	}

	for offset, method := range candidates {
		values, err := decodeSpellUnlockCosts(data, offset)
		if err != nil {
			return nil, spellUnlockCostMatch{}, err
		}
		return values, spellUnlockCostMatch{Source: exePath, Offset: offset, Method: method}, nil
	}

	return nil, spellUnlockCostMatch{}, fmt.Errorf("spell AP unlock cost table was not found in %q", exePath)
}

func encodeUint16LE(values []int) []byte {
	encoded := make([]byte, len(values)*2)
	for i, value := range values {
		encoded[i*2] = byte(value)
		encoded[i*2+1] = byte(value >> 8)
	}
	return encoded
}

func findAllBytes(data []byte, pattern []byte) []int {
	var matches []int
	for offset := 0; offset <= len(data)-len(pattern); {
		index := bytes.Index(data[offset:], pattern)
		if index < 0 {
			break
		}
		match := offset + index
		matches = append(matches, match)
		offset = match + 1
	}
	return matches
}

func decodeSpellUnlockCosts(data []byte, offset int) ([]int, error) {
	if offset < 0 || offset+spellUnlockCostCount*2 > len(data) || offset%2 != 0 {
		return nil, fmt.Errorf("invalid spell AP unlock cost table offset 0x%X", offset)
	}

	values := make([]int, spellUnlockCostCount)
	nonZero := 0
	for i := 0; i < spellUnlockCostCount; i++ {
		value := int(data[offset+i*2]) | int(data[offset+i*2+1])<<8
		if value < 0 || value > 20 {
			return nil, fmt.Errorf("invalid spell AP unlock cost %d at spell index %d from table offset 0x%X", value, i, offset)
		}
		if value != 0 {
			nonZero++
		}
		values[i] = value
	}
	if nonZero < spellUnlockCostCount {
		return nil, fmt.Errorf("spell AP unlock cost table at 0x%X has %d zero values", offset, spellUnlockCostCount-nonZero)
	}
	return values, nil
}

func loadSpellTreeUnlockData(tpeRoot string, spheres []spellSphereData) (spellUnlockDataFile, error) {
	exePath := envOrDefault("TPE_EXE", filepath.Join(tpeRoot, defaultTpeExeName))
	data, err := os.ReadFile(exePath)
	if err != nil {
		return spellUnlockDataFile{}, fmt.Errorf("read TPE exe %q for spell tree unlocks: %w", exePath, err)
	}

	tableOffset, err := findHeroSkillTableOffset(data)
	if err != nil {
		return spellUnlockDataFile{}, fmt.Errorf("find spell tree unlock table in %q: %w", exePath, err)
	}

	sphereByIndex := map[int]string{}
	for _, sphere := range spheres {
		sphereByIndex[sphere.Index] = sphere.Name
	}

	out := spellUnlockDataFile{
		Source:  exePath,
		Offset:  tableOffset,
		Match:   "hero race/class skill table",
		Spheres: map[int]spellSphereUnlockData{},
	}
	for index, name := range sphereByIndex {
		out.Spheres[index] = spellSphereUnlockData{Name: name}
	}

	raceNames := []string{
		"Knights", "Dwarves", "Undead", "Barbarians", "Minotaurs", "Orcs", "High Elves", "Wood Elves",
		"Dark Elves", "Fey", "Dark Dwarves", "Daemons", "Empire", "Ssrathi", "Swarm", "Plaguelords",
	}
	classNames := []string{
		"Warrior", "Chieftain", "Ranger", "Deathknight", "Dragonslayer", "Warlock", "Thief", "Assassin",
		"Bard", "Merchant", "Priest", "Tinker", "Paladin", "Healer", "Druid", "Runemaster", "Shaman",
		"Elementalist", "Defiler", "Archmage", "Necromancer", "Pyromancer", "Summoner", "Alchemist",
		"Illusionist", "Ice Mage", "Lichelord", "Sage", "Monk", "Venomancer", "Blightlord", "Rogue",
		"Chronomancer", "Inquisitor",
	}

	for raceIndex, raceName := range raceNames {
		setOffset := tableOffset + raceIndex*heroSkillsPerSet*8
		for _, skill := range decodeHeroSkillSet(data, setOffset) {
			for _, sphereIndex := range sphereIndexesForHeroSkill(skill.Skill) {
				addSpellUnlock(&out, sphereIndex, spellUnlockEntry{Name: raceName, AvailableAt: skill.AvailableAt}, true)
			}
		}
	}

	classTableOffset := tableOffset + heroRaceSkillSets*heroSkillsPerSet*8
	for classIndex, className := range classNames {
		setOffset := classTableOffset + classIndex*heroSkillsPerSet*8
		for _, skill := range decodeHeroSkillSet(data, setOffset) {
			for _, sphereIndex := range sphereIndexesForHeroSkill(skill.Skill) {
				addSpellUnlock(&out, sphereIndex, spellUnlockEntry{Name: className, AvailableAt: skill.AvailableAt}, false)
			}
		}
	}

	for _, sphere := range spheres {
		if sphere.Index == 12 {
			continue
		}
		addSpellUnlock(&out, sphere.Index, spellUnlockEntry{Name: "Archmage", AvailableAt: 1}, false)
	}

	return out, nil
}

func findHeroSkillTableOffset(data []byte) (int, error) {
	signature := encodeHeroSkillEntries([]heroSkillEntry{
		{Skill: 67, AvailableAt: 1, Level: 1},
		{Skill: 8, AvailableAt: 1, Level: 1},
		{Skill: 2, AvailableAt: 6, Level: 0},
		{Skill: 5, AvailableAt: 12, Level: 0},
		{Skill: 34, AvailableAt: 20, Level: 0},
		{Skill: 68, AvailableAt: 1, Level: 1},
	})

	matches := findAllBytes(data, signature)
	validMatches := make([]int, 0, len(matches))
	totalEntries := (heroRaceSkillSets + heroClassSkillSets) * heroSkillsPerSet
	for _, offset := range matches {
		if offset%4 != 0 {
			continue
		}
		if validateHeroSkillTable(data, offset, totalEntries) == nil {
			validMatches = append(validMatches, offset)
		}
	}
	if len(validMatches) == 0 {
		return 0, fmt.Errorf("hero skill table signature was not found")
	}
	if len(validMatches) > 1 {
		parts := make([]string, 0, len(validMatches))
		for _, offset := range validMatches {
			parts = append(parts, fmt.Sprintf("0x%X", offset))
		}
		return 0, fmt.Errorf("hero skill table signature matched multiple offsets: %s", strings.Join(parts, ", "))
	}
	return validMatches[0], nil
}

func encodeHeroSkillEntries(entries []heroSkillEntry) []byte {
	encoded := make([]byte, len(entries)*8)
	for i, entry := range entries {
		offset := i * 8
		encoded[offset] = byte(entry.Skill)
		encoded[offset+1] = byte(entry.Skill >> 8)
		encoded[offset+2] = byte(entry.Skill >> 16)
		encoded[offset+3] = byte(entry.Skill >> 24)
		encoded[offset+4] = byte(entry.AvailableAt)
		encoded[offset+5] = byte(entry.AvailableAt >> 8)
		encoded[offset+6] = byte(entry.Level)
		encoded[offset+7] = byte(entry.Level >> 8)
	}
	return encoded
}

func validateHeroSkillTable(data []byte, offset int, entries int) error {
	if offset < 0 || offset+entries*8 > len(data) {
		return fmt.Errorf("invalid hero skill table offset 0x%X", offset)
	}
	for i := 0; i < entries; i++ {
		entry := decodeHeroSkillEntry(data, offset+i*8)
		if entry.Skill < 0 || entry.Skill >= 170 {
			return fmt.Errorf("invalid hero skill id %d at table entry %d", entry.Skill, i)
		}
		if entry.AvailableAt < 0 || entry.AvailableAt > 30 {
			return fmt.Errorf("invalid hero skill availability %d at table entry %d", entry.AvailableAt, i)
		}
		if entry.Level < 0 || entry.Level > 20 {
			return fmt.Errorf("invalid hero skill level %d at table entry %d", entry.Level, i)
		}
	}
	return nil
}

func decodeHeroSkillSet(data []byte, offset int) []heroSkillEntry {
	entries := make([]heroSkillEntry, 0, heroSkillsPerSet)
	for i := 0; i < heroSkillsPerSet; i++ {
		entries = append(entries, decodeHeroSkillEntry(data, offset+i*8))
	}
	return entries
}

func decodeHeroSkillEntry(data []byte, offset int) heroSkillEntry {
	return heroSkillEntry{
		Skill:       int(data[offset]) | int(data[offset+1])<<8 | int(data[offset+2])<<16 | int(data[offset+3])<<24,
		AvailableAt: int(data[offset+4]) | int(data[offset+5])<<8,
		Level:       int(data[offset+6]) | int(data[offset+7])<<8,
	}
}

func sphereIndexesForHeroSkill(skill int) []int {
	if skill >= 10 && skill <= 22 {
		return []int{skill - 10}
	}
	switch skill {
	case 110:
		return []int{13}
	case 128:
		return []int{14}
	default:
		return nil
	}
}

func addSpellUnlock(data *spellUnlockDataFile, sphereIndex int, entry spellUnlockEntry, race bool) {
	sphere := data.Spheres[sphereIndex]
	if sphere.Name == "" {
		return
	}
	if race {
		if !hasSpellUnlockEntry(sphere.Races, entry.Name) {
			sphere.Races = append(sphere.Races, entry)
		}
	} else if !hasSpellUnlockEntry(sphere.Classes, entry.Name) {
		sphere.Classes = append(sphere.Classes, entry)
	}
	data.Spheres[sphereIndex] = sphere
}

func hasSpellUnlockEntry(entries []spellUnlockEntry, name string) bool {
	for _, entry := range entries {
		if entry.Name == name {
			return true
		}
	}
	return false
}

func loadTpeVersion(tpeRoot string) (tpeVersionData, error) {
	exePath := envOrDefault("TPE_EXE", filepath.Join(tpeRoot, defaultTpeExeName))
	parts, err := readWindowsFileVersion(exePath)
	if err != nil {
		return tpeVersionData{}, err
	}

	raw := fmt.Sprintf("%d.%d.%d.%d", parts[0], parts[1], parts[2], parts[3])
	return tpeVersionData{
		Raw:     raw,
		Display: formatTpeVersion(parts),
		Source:  exePath,
	}, nil
}

func formatTpeVersion(parts [4]uint16) string {
	base := fmt.Sprintf("%d.%d.%d", parts[0], parts[1], parts[2])
	if parts[3] == 0 {
		return base
	}
	if parts[3] <= 26 {
		return fmt.Sprintf("%s%c", base, rune('a'+parts[3]-1))
	}
	return fmt.Sprintf("%s.%d", base, parts[3])
}

func readWindowsFileVersion(path string) ([4]uint16, error) {
	var zero [4]uint16

	versionDLL := syscall.NewLazyDLL("version.dll")
	getFileVersionInfoSize := versionDLL.NewProc("GetFileVersionInfoSizeW")
	getFileVersionInfo := versionDLL.NewProc("GetFileVersionInfoW")
	verQueryValue := versionDLL.NewProc("VerQueryValueW")

	pathPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return zero, fmt.Errorf("prepare TPE exe path %q: %w", path, err)
	}

	size, _, _ := getFileVersionInfoSize.Call(uintptr(unsafe.Pointer(pathPtr)), 0)
	if size == 0 {
		return zero, fmt.Errorf("read version size from %q: no Windows version resource found", path)
	}

	buffer := make([]byte, size)
	ok, _, callErr := getFileVersionInfo.Call(
		uintptr(unsafe.Pointer(pathPtr)),
		0,
		size,
		uintptr(unsafe.Pointer(&buffer[0])),
	)
	if ok == 0 {
		return zero, fmt.Errorf("read version info from %q: %w", path, callErr)
	}

	rootPtr, err := syscall.UTF16PtrFromString(`\`)
	if err != nil {
		return zero, fmt.Errorf("prepare version resource root: %w", err)
	}

	var fixedInfoPtr uintptr
	var fixedInfoLen uint32
	ok, _, callErr = verQueryValue.Call(
		uintptr(unsafe.Pointer(&buffer[0])),
		uintptr(unsafe.Pointer(rootPtr)),
		uintptr(unsafe.Pointer(&fixedInfoPtr)),
		uintptr(unsafe.Pointer(&fixedInfoLen)),
	)
	if ok == 0 {
		return zero, fmt.Errorf("query fixed version info from %q: %w", path, callErr)
	}
	if fixedInfoLen < 52 {
		return zero, fmt.Errorf("query fixed version info from %q: expected at least 52 bytes, got %d", path, fixedInfoLen)
	}

	info := (*vsFixedFileInfo)(unsafe.Pointer(fixedInfoPtr))
	if info.Signature != 0xFEEF04BD {
		return zero, fmt.Errorf("query fixed version info from %q: invalid signature 0x%X", path, info.Signature)
	}

	return [4]uint16{
		uint16(info.FileVersionMS >> 16),
		uint16(info.FileVersionMS),
		uint16(info.FileVersionLS >> 16),
		uint16(info.FileVersionLS),
	}, nil
}

type vsFixedFileInfo struct {
	Signature        uint32
	StrucVersion     uint32
	FileVersionMS    uint32
	FileVersionLS    uint32
	ProductVersionMS uint32
	ProductVersionLS uint32
	FileFlagsMask    uint32
	FileFlags        uint32
	FileOS           uint32
	FileType         uint32
	FileSubtype      uint32
	FileDateMS       uint32
	FileDateLS       uint32
}

func spellRecordFor(records map[int]*spellData, index int) *spellData {
	record, ok := records[index]
	if !ok {
		record = &spellData{Index: index, SphereIndex: -1}
		records[index] = record
	}
	return record
}

func spellIconExtension(iconRoot string, index int) string {
	for _, ext := range []string{".webp", ".png"} {
		if _, err := os.Stat(filepath.Join(iconRoot, fmt.Sprintf("%d%s", index, ext))); err == nil {
			return ext
		}
	}
	return ""
}

func tagSuffixInt(tag string, prefix string) (int, bool) {
	value := strings.TrimPrefix(tag, prefix)
	if value == tag || value == "" {
		return 0, false
	}
	number, err := strconv.Atoi(value)
	return number, err == nil
}

func spellSpecTag(tag string) (int, int, bool) {
	parts := strings.Split(strings.TrimPrefix(tag, "SPELL_SPEC_"), "_")
	if len(parts) != 2 {
		return 0, 0, false
	}
	spellIndex, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, false
	}
	specIndex, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, false
	}
	return spellIndex, specIndex, true
}

func spellTier(slot int) string {
	tiers := map[int]string{
		0: "0",
		1: "T1",
		2: "B1",
		3: "TT2",
		4: "TB2",
		5: "BT2",
		6: "BB2",
		7: "T3",
		8: "B3",
		9: "4",
	}
	return tiers[slot]
}

func sortInts(values []int) {
	for i := 1; i < len(values); i++ {
		value := values[i]
		j := i - 1
		for j >= 0 && values[j] > value {
			values[j+1] = values[j]
			j--
		}
		values[j+1] = value
	}
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		value := values[i]
		j := i - 1
		for j >= 0 && values[j] > value {
			values[j+1] = values[j]
			j--
		}
		values[j+1] = value
	}
}

func parseStatTOML(path string, isBuilding bool) (statRecord, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return statRecord{}, fmt.Errorf("read %q: %w", path, err)
	}

	record := statRecord{IsBuilding: isBuilding}
	section := ""
	armorWords := map[string]int{}

	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.Trim(line, "[]")
			section = strings.Trim(section, "[]")
			continue
		}

		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}

		key := strings.TrimSpace(parts[0])
		value := strings.TrimSpace(parts[1])
		value = strings.Trim(value, `"`)

		switch section {
		case "":
			switch key {
			case "id":
				record.Code = strings.ToUpper(value)
			case "name":
				record.Name = value
			}
		case "general_stats":
			assignInt(value, func(number int) {
				switch key {
				case "combat":
					record.Combat = number
				case "speed":
					record.Speed = number
				case "resistance":
					record.Resistance = number
				case "hits":
					record.Hits = number
				case "view":
					record.View = number
				}
			})
		case "armor":
			assignInt(value, func(number int) {
				armorWords[key] = number
			})
		case "damage":
			assignInt(value, func(number int) {
				switch key {
				case "damage":
					record.Damage = number
				case "type":
					record.DamageType = number
				case "range":
					record.Range = number
				}
			})
		}
	}

	record.Armor = unpackArmor(
		armorWords["armor"],
		armorWords["strong_type"],
		armorWords["weak_type"],
		armorWords["unused1"],
	)

	return record, nil
}

func assignInt(value string, assign func(int)) {
	number, err := strconv.Atoi(value)
	if err != nil {
		return
	}
	assign(number)
}

func unpackArmor(armor int, strongType int, weakType int, magic int) [7]int {
	return [7]int{
		armor & 0xff,
		(armor >> 8) & 0xff,
		strongType & 0xff,
		(strongType >> 8) & 0xff,
		weakType & 0xff,
		(weakType >> 8) & 0xff,
		magic & 0xff,
	}
}

func emptyIfZero(value int) string {
	if value == 0 {
		return ""
	}
	return strconv.Itoa(value)
}

func formatArmor(armor [7]int) string {
	return formatArmorPartial(armor, 7)
}

func formatArmorPartial(armor [7]int, count int) string {
	names := []string{"Piercing", "Slashing", "Crushing", "Fire", "Cold", "Electric", "Magic"}
	parts := make([]string, 0, count)
	for i := 0; i < count; i++ {
		parts = append(parts, fmt.Sprintf("%s %d", names[i], armor[i]))
	}
	return strings.Join(parts, ", ")
}

func damageTypeName(value int) string {
	names := map[int]string{
		0:  "Piercing",
		1:  "Ice",
		2:  "Electric",
		3:  "Fire",
		4:  "Magic",
		5:  "Crushing",
		6:  "Slashing",
		7:  "Physical",
		8:  "Piercing/Slashing",
		9:  "Elemental",
		10: "All",
		11: "Piercing/Fire",
		12: "Piercing/Slashing/Magic",
		13: "Piercing/Slashing/Electric",
		14: "Piercing/Slashing/Fire",
		15: "Piercing/Slashing/Ice",
		16: "Slashing/Electric",
		17: "Slashing/Ice",
		18: "Crushing/Fire",
		19: "Piercing/Ice",
		20: "Elemental/Magic",
		21: "Ice/Electric",
		22: "Piercing/Crushing",
		23: "Slashing/Crushing",
		24: "Piercing/Magic",
		25: "Slashing/Magic",
		26: "Slashing/Fire",
		27: "Crushing/Ice",
		28: "Piercing/Electric",
		29: "Electric/Magic",
		30: "Fire/Magic",
		31: "Crushing/Electric",
		32: "Crushing/Magic",
		33: "Fire/Electric",
		34: "Fire/Ice",
		35: "Ice/Magic",
	}
	if name, ok := names[value]; ok {
		return name
	}
	return fmt.Sprintf("Unknown(%d)", value)
}
