package job

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/gocasters/rankr/contributorapp/service/contributor"
	"github.com/gocasters/rankr/pkg/cachemanager"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/xuri/excelize/v2"
)

type importTestJobRepo struct {
	Repository
	job Job
}

func (r *importTestJobRepo) GetJobByID(
	_ context.Context,
	_ uint,
) (Job, error) {
	return r.job, nil
}

func (r *importTestJobRepo) UpdateStatus(
	_ context.Context,
	_ uint,
	status Status,
) error {
	r.job.Status = status
	return nil
}

func (r *importTestJobRepo) UpdateJob(
	_ context.Context,
	j Job,
) error {
	r.job = j
	return nil
}

type importTestFailRepo struct {
	FailRepository
	records []FailRecord
}

func (r *importTestFailRepo) Create(
	_ context.Context,
	record FailRecord,
) error {
	r.records = append(r.records, record)
	return nil
}

type importTestContributorRepo struct {
	contributor.Repository
	created []contributor.Contributor
	lookups []string
}

func (r *importTestContributorRepo) GetContributorByGitHubUsername(
	_ context.Context,
	username string,
) (*contributor.Contributor, error) {
	r.lookups = append(r.lookups, username)
	return nil, contributor.ErrNotFoundGithubUsername
}

func (r *importTestContributorRepo) CreateContributor(
	_ context.Context,
	c contributor.Contributor,
) (*contributor.Contributor, error) {
	c.ID = int64(len(r.created) + 1)
	r.created = append(r.created, c)
	return &c, nil
}

func TestProcessJob_ImportValidation(t *testing.T) {
	ctx := context.Background()

	csvContent := "github_id,github_username,privacy_mode,email\n" +
		"101,alice01,real,alice@example.com\n" +
		"102,bob002,REAL,bob@example.com\n" +
		"103,carol03,anonymous,carol@example.com\n" +
		"104,david01,,david@example.com\n" +
		"105,jack001,yes,jack@example.com\n"

	xlsxRows := [][]interface{}{
		{"github_id", "github_username", "privacy_mode", "email"},
		{101, "alice01", "real", "alice@example.com"},
		{102, "bob002", "REAL", "bob@example.com"},
		{103, "carol03", "anonymous", "carol@example.com"},
		{104, "david01", "", "david@example.com"},
		{105, "jack001", "yes", "jack@example.com"},
	}

	tests := []struct {
		name      string
		fileName  string
		writeFile func(t *testing.T, path string)
	}{
		{
			name:     "CSV",
			fileName: "contributors.csv",
			writeFile: func(t *testing.T, path string) {
				require.NoError(t, os.WriteFile(
					path,
					[]byte(csvContent),
					0600,
				))
			},
		},
		{
			name:     "XLSX",
			fileName: "contributors.xlsx",
			writeFile: func(t *testing.T, path string) {
				f := excelize.NewFile()
				defer func() {
					_ = f.Close()
				}()

				for rowIndex, row := range xlsxRows {
					for colIndex, value := range row {
						cell, err := excelize.CoordinatesToCellName(
							colIndex+1,
							rowIndex+1,
						)
						require.NoError(t, err)

						require.NoError(t, f.SetCellValue(
							"Sheet1",
							cell,
							value,
						))
					}
				}

				require.NoError(t, f.SaveAs(path))
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filePath := filepath.Join(t.TempDir(), tt.fileName)

			tt.writeFile(t, filePath)

			jobRepo := &importTestJobRepo{
				job: Job{
					ID:       1,
					FileName: tt.fileName,
					FilePath: filePath,
					Status:   Pending,
				},
			}

			failRepo := &importTestFailRepo{}
			contributorRepo := &importTestContributorRepo{}

			contributorSvc := contributor.NewService(
				contributorRepo,
				cachemanager.CacheManager{},
				contributor.NewValidator(),
			)

			adapter := NewContributorAdapter(contributorSvc)

			svc := NewService(
				ConfigJob{
					CsvFile:      ".csv",
					XlsxFile:     ".xlsx",
					ProcessCount: 2,
					BufferSize:   2,
				},
				jobRepo,
				nil,
				adapter,
				failRepo,
				nil,
			)

			err := svc.ProcessJob(ctx, 1)
			require.NoError(t, err)

			// Job summary
			assert.Equal(t, 5, jobRepo.job.TotalRecords)
			assert.Equal(t, 2, jobRepo.job.SuccessCount)
			assert.Equal(t, 3, jobRepo.job.FailCount)
			assert.Equal(t, PartialSuccess, jobRepo.job.Status)

			// Failed records
			require.Len(t, failRepo.records, 3)

			var failedRows []int

			for _, record := range failRepo.records {
				assert.Equal(t, uint(1), record.JobID)
				assert.Equal(t, ErrTypeValidation, record.ErrType)

				failedRows = append(
					failedRows,
					record.RecordNumber,
				)
			}

			assert.ElementsMatch(t, []int{2, 4, 5}, failedRows)

			// Created contributors
			require.Len(t, contributorRepo.created, 2)

			var createdUsernames []string

			for _, c := range contributorRepo.created {
				createdUsernames = append(
					createdUsernames,
					c.GitHubUsername,
				)
			}

			assert.ElementsMatch(
				t,
				[]string{"alice01", "carol03"},
				createdUsernames,
			)

			// Repository lookups
			assert.ElementsMatch(
				t,
				[]string{"alice01", "carol03"},
				contributorRepo.lookups,
			)
		})
	}
}
