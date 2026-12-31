package main

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/nreymundo/moneyrows/internal/database"
	"github.com/nreymundo/moneyrows/internal/diagnostics"
	"github.com/nreymundo/moneyrows/internal/importer"
	"github.com/nreymundo/moneyrows/internal/reports"
	"github.com/nreymundo/moneyrows/internal/transactions"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() (result error) {
	source := flag.String("csv", "", "unchanged CSV snapshot")
	settings := flag.String("format", "", "confirmed source format JSON")
	prior := flag.String("previous", "", "private review JSON with decisions")
	fresh := flag.Bool("fresh", false, "confirm fresh decisions for identical rows in this exact snapshot")
	output := flag.String("out", "", "new private review JSON file")
	destination := flag.String("import-into", "", "commit the ready -previous review to an initialized empty database (absolute path)")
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
	var report importer.Report
	var service *transactions.Service
	var reporting *reports.Service
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if *destination == "" {
		report, err = importer.Review(data, format, previous, *fresh)
		if err != nil {
			return err
		}
	} else {
		if previous == nil || !previous.Ready {
			return errors.New("import requires a ready -previous review")
		}
		storage, err := os.Stat(filepath.Dir(*destination))
		evidence, outErr := os.Stat(filepath.Dir(*output))
		if err != nil || outErr != nil || os.SameFile(storage, evidence) {
			return errors.New("use separate database and private evidence directories")
		}
		db, err := database.OpenForImport(ctx, *destination)
		if err != nil {
			return errors.New("cannot open destination; check exclusive access, storage and current schema")
		}
		defer func() {
			if db.Close() != nil {
				if result == nil {
					result = errors.New("import committed; do not rerun")
				}
				result = errors.Join(result, errors.New("database close failed; keep fenced and inspect before proceeding"))
			}
		}()
		metrics := diagnostics.NewMetrics()
		service = transactions.NewService(db.Writer(), db.Reader(), time.Now, metrics)
		reporting = reports.NewService(db.Reader(), metrics)
	}
	file, err := os.OpenFile(*output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errors.New("cannot create review; choose a new private file")
	}
	if service != nil {
		report, err = importer.Import(ctx, service, reporting, data, format, previous, *fresh)
		if err != nil {
			_ = file.Close()
			if errors.Is(err, transactions.ErrNonemptyDestination) {
				return transactions.ErrNonemptyDestination
			}
			return errors.New("import failed; verify the exact ready review and inspect destination before retrying")
		}
	}
	err = json.MarshalWrite(file, report, jsontext.WithIndent("  "))
	if errors.Join(err, file.Sync(), file.Close()) != nil {
		if service != nil {
			return errors.New("import committed but evidence incomplete; keep fenced and do not rerun")
		}
		return errors.New("incomplete review; discard output")
	}
	if service != nil && !report.Reconciliation.Matched {
		return errors.New("import committed; reconciliation failed, keep fenced and do not rerun")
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
