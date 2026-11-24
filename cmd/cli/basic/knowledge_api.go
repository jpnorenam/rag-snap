package basic

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/internal/apiclient"
)

// listIndexesAPI lists knowledge bases via the daemon, matching the direct-mode
// listIndexes output.
func (cmd *knowledgeCommand) listIndexesAPI(ctx context.Context, dc *apiclient.Client) error {
	bases, err := dc.ListKnowledge(ctx)
	if err != nil {
		return err
	}
	if len(bases) == 0 {
		fmt.Println("No knowledge base indexes found.")
		return nil
	}
	rows := make([]baseListRow, 0, len(bases))
	for _, b := range bases {
		rows = append(rows, baseListRow{
			Name: b.Name, Health: b.Health, Status: b.Status, Docs: b.DocsCount, Size: b.StoreSize,
			Legacy: b.Legacy, ReadOnly: b.ReadOnly,
		})
		if b.Subscription != nil {
			rows[len(rows)-1].Subscription = b.Subscription.State
		}
		rows[len(rows)-1].SourceHealth = fromAPIBaseHealth(b.SourceHealth)
	}
	printBaseList(rows)
	return nil
}

// listSourcesAPI lists sources via the daemon, matching the direct-mode
// listSources output. An optional index filter selects a single base.
func (cmd *knowledgeCommand) listSourcesAPI(ctx context.Context, dc *apiclient.Client, args []string) error {
	var bases []apiclient.KnowledgeBase
	if len(args) > 0 {
		bases = []apiclient.KnowledgeBase{{Name: args[0]}}
	} else {
		var err error
		bases, err = dc.ListKnowledge(ctx)
		if err != nil {
			return err
		}
	}

	sourceListHeader()
	found := false
	for _, b := range bases {
		sources, err := dc.ListSources(ctx, b.Name)
		if err != nil {
			return err
		}
		for _, s := range sources {
			found = true
			sourceListRow(s.SourceID, b.Name, s.Label, s.Origin.Kind, s.Status, s.ChunkCount, s.LastCheckedAt, s.LastChangedAt,
				fromAPISourceHealth(s.Health))
		}
	}
	if !found {
		fmt.Println("No ingested sources found.")
	}
	return nil
}

// printSourceMetadata renders a source fetched from the daemon, matching the
// direct-mode metadata command output. base carries the base's review
// interval in its source health; it is nil for a base without one.
func printSourceMetadata(knowledgeBaseName string, meta *apiclient.Source, base *apiclient.BaseHealth) {
	var days int
	var own bool
	if base != nil {
		days, own = base.ReviewIntervalDays, base.IntervalOverridden
	}
	printSourceRecord(knowledgeBaseName, sourceRecordView{
		Health:             fromAPISourceHealth(meta.Health),
		BaseIntervalDays:   days,
		BaseIntervalOwn:    own,
		SourceID:           meta.SourceID,
		Status:             meta.Status,
		FileName:           meta.FileName,
		ContentType:        meta.ContentType,
		ContentLength:      meta.ContentLength,
		Label:              meta.Label,
		Checksum:           meta.Checksum,
		ChunkCount:         meta.ChunkCount,
		ChunkSize:          meta.ChunkSize,
		ChunkOverlap:       meta.ChunkOverlap,
		Title:              meta.Title,
		Author:             meta.Author,
		Language:           meta.Language,
		OriginKind:         meta.Origin.Kind,
		OriginLocation:     meta.Origin.Location,
		OriginVersion:      meta.Origin.Version,
		GroupID:            meta.Origin.GroupID,
		IngestedAt:         meta.IngestedAt,
		UpdatedAt:          meta.UpdatedAt,
		LastCheckedAt:      meta.LastCheckedAt,
		LastChangedAt:      meta.LastChangedAt,
		LastVerifiedAt:     meta.LastVerifiedAt,
		VerifiedBy:         meta.VerifiedBy,
		ReviewIntervalDays: meta.ReviewIntervalDays,
		Description:        meta.Description,
		DescriptionSource:  meta.DescriptionSource,
	})
}

// sourceRecordView is the shape both the direct and the daemon metadata
// commands print, so their output cannot drift apart.
type sourceRecordView struct {
	SourceID, Status, FileName, ContentType string
	ContentLength                           int64
	Label, Checksum                         string
	ChunkCount, ChunkSize, ChunkOverlap     int
	Title, Author, Language                 string
	OriginKind, OriginLocation              string
	OriginVersion, GroupID                  string
	IngestedAt, UpdatedAt                   string
	LastCheckedAt, LastChangedAt            string
	LastVerifiedAt                          *string
	VerifiedBy                              string
	ReviewIntervalDays                      *int
	Description, DescriptionSource          string
	// Health is the source's health state; nil when it has none.
	Health *knowledge.SourceHealth
	// BaseIntervalDays is the base's review interval (0 when the base does
	// not track source health) and BaseIntervalOwn whether it is the base's
	// own rather than the default.
	BaseIntervalDays int
	BaseIntervalOwn  bool
}

// printSourceRecord renders one source's metadata for the metadata command.
func printSourceRecord(knowledgeBaseName string, v sourceRecordView) {
	orDash := func(s string) string {
		if s == "" {
			return "-"
		}
		return s
	}
	fmt.Printf("Source ID:      %s\n", v.SourceID)
	fmt.Printf("Knowledge base: %s\n", knowledgeBaseName)
	fmt.Printf("Status:         %s\n", v.Status)
	fmt.Printf("Origin:         %s %s\n", orDash(v.OriginKind), v.OriginLocation)
	if v.OriginVersion != "" {
		fmt.Printf("Version:        %s\n", v.OriginVersion)
	}
	if v.GroupID != "" {
		fmt.Printf("Group:          %s\n", v.GroupID)
	}
	fmt.Printf("File name:      %s\n", v.FileName)
	fmt.Printf("Content type:   %s\n", v.ContentType)
	fmt.Printf("Content length: %d bytes\n", v.ContentLength)
	fmt.Printf("Label:          %s\n", v.Label)
	fmt.Printf("Checksum:       %s\n", v.Checksum)
	fmt.Printf("Chunks:         %d (size=%d, overlap=%d)\n", v.ChunkCount, v.ChunkSize, v.ChunkOverlap)
	fmt.Printf("Ingested at:    %s\n", v.IngestedAt)
	fmt.Printf("Last checked:   %s\n", orDash(v.LastCheckedAt))
	fmt.Printf("Last changed:   %s\n", orDash(v.LastChangedAt))
	fmt.Printf("Updated at:     %s\n", v.UpdatedAt)
	verified := "never"
	if v.LastVerifiedAt != nil && *v.LastVerifiedAt != "" {
		verified = *v.LastVerifiedAt
		if v.VerifiedBy != "" {
			verified += " by " + v.VerifiedBy
		}
	}
	fmt.Printf("Last verified:  %s\n", verified)
	review := "default"
	switch {
	case v.BaseIntervalDays > 0:
		review = reviewText(v.BaseIntervalDays, v.BaseIntervalOwn)
	case v.ReviewIntervalDays != nil:
		review = fmt.Sprintf("every %d days", *v.ReviewIntervalDays)
	}
	fmt.Printf("Review:         %s\n", review)
	if v.Health != nil {
		fmt.Printf("Health:         %s\n", sourceHealthDetail(v.Health))
	}
	description := "-"
	if v.Description != "" {
		description = v.Description
		if v.DescriptionSource != "" {
			description += " (" + v.DescriptionSource + ")"
		}
	}
	fmt.Printf("Description:    %s\n", description)
	if v.Title != "" {
		fmt.Printf("Title:          %s\n", v.Title)
	}
	if v.Author != "" {
		fmt.Printf("Author:         %s\n", v.Author)
	}
	if v.Language != "" {
		fmt.Printf("Language:       %s\n", v.Language)
	}
}

// sourceListHeader and sourceListRow format `knowledge list --sources` in
// both modes.
func sourceListHeader() {
	fmt.Printf("%-50s %-30s %-16s %-8s %-12s %-8s %-20s %-20s %s\n",
		"SOURCE ID", "KNOWLEDGE BASE", "LABEL", "ORIGIN", "STATUS", "CHUNKS", "LAST CHECKED", "LAST CHANGED", "HEALTH")
}

func sourceListRow(sourceID, kb, label, origin, status string, chunks int, lastChecked, lastChanged string, health *knowledge.SourceHealth) {
	dash := func(s string) string {
		if s == "" {
			return "-"
		}
		return s
	}
	fmt.Printf("%-50s %-30s %-16s %-8s %-12s %-8d %-20s %-20s %s\n",
		sourceID, kb, label, dash(origin), status, chunks, dash(lastChecked), dash(lastChanged), sourceHealthText(health))
}

// printDeletePreview prints the header shown before a knowledge base deletion.
func printDeletePreview(knowledgeBaseName, indexName string, sourceCount int) {
	if sourceCount == 0 {
		fmt.Printf("Knowledge base '%s' has no ingested sources.\n", knowledgeBaseName)
		return
	}
	fmt.Printf("The following %d source(s) will be permanently deleted:\n\n", sourceCount)
	fmt.Printf("  %-50s %-12s %-8s %-20s\n", "SOURCE ID", "STATUS", "CHUNKS", "INGESTED AT")
}

// confirmDeletion prompts the operator to type the knowledge base name to
// confirm a destructive delete, returning an error if it does not match.
func confirmDeletion(knowledgeBaseName, indexName string) error {
	fmt.Printf("\nThis will permanently delete the knowledge base '%s' and all its data.\n", knowledgeBaseName)
	fmt.Printf("Type the knowledge base name to confirm: ")

	reader := bufio.NewReader(os.Stdin)
	input, err := reader.ReadString('\n')
	if err != nil {
		return fmt.Errorf("reading confirmation: %w", err)
	}
	if strings.TrimSpace(input) != knowledgeBaseName {
		return fmt.Errorf("confirmation does not match — deletion aborted")
	}
	return nil
}
