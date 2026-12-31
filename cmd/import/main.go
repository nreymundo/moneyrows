package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/nreymundo/moneyrows/internal/importer"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	source := flag.String("csv", "", "unchanged CSV snapshot")
	settings := flag.String("format", "", "confirmed source format JSON")
	prior := flag.String("previous", "", "private review JSON with decisions")
	fresh := flag.Bool("fresh", false, "confirm fresh decisions for identical rows in this exact snapshot")
	output := flag.String("out", "", "new private review JSON file")
	flag.Parse()
	if *source == "" || *settings == "" || *output == "" || flag.NArg() != 0 {
		return errors.New("expected -csv, -format and -out; see -help")
	}
	var format importer.Format
	if !readJSON(*settings, &format) {
		return errors.New("cannot read source format JSON")
	}
	var previous *importer.Report
	if *prior != "" && (!readJSON(*prior, &previous) || previous == nil || len(previous.Rows) == 0) {
		return errors.New("cannot read previous review JSON")
	}
	data, err := os.ReadFile(*source)
	if err != nil {
		return errors.New("cannot read source CSV")
	}
	report, err := importer.Review(data, format, previous, *fresh)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(*output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errors.New("cannot create review; choose a new private file")
	}
	err = json.MarshalWrite(file, report, jsontext.WithIndent("  "))
	if closeErr := file.Close(); err != nil || closeErr != nil {
		return errors.New("incomplete review; discard output")
	}
	if !report.Ready {
		return errors.New("review written; resolve issues or inspect unused decisions")
	}
	return nil
}

func readJSON(path string, value any) bool {
	data, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(data, value, json.RejectUnknownMembers(true)) == nil
}
