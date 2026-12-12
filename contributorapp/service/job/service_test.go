package job

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/gocasters/rankr/contributorapp/service/contributor"
	"github.com/gocasters/rankr/pkg/cachemanager"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/xuri/excelize/v2"
)

type importTestJobRepo struct {
	mock.Mock
	job Job
}

func (r *importTestJobRepo) CreateJob(
	ctx context.Context,
	job Job,
) (uint, error) {
	args := r.Called(ctx, job)
	return args.Get(0).(uint), args.Error(1)
}

func (r *importTestJobRepo) GetJobByIdempotencyKey(
	ctx context.Context,
	key string,
) (*Job, error) {
	args := r.Called(ctx, key)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*Job), args.Error(1)
}

func (r *importTestJobRepo) GetJobByFileHash(
	ctx context.Context,
	fileHash string,
) (*Job, error) {
	args := r.Called(ctx, fileHash)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*Job), args.Error(1)
}

func (r *importTestJobRepo) GetJobByID(
	ctx context.Context,
	id uint,
) (Job, error) {
	args := r.Called(ctx, id)
	if args.Get(0) == nil {
		return Job{}, args.Error(1)
	}
	return args.Get(0).(Job), args.Error(1)
}

func (r *importTestJobRepo) UpdateStatus(
	ctx context.Context,
	id uint,
	status Status,
) error {
	args := r.Called(ctx, id, status)
	if args.Error(0) == nil {
		r.job.Status = status
	}
	return args.Error(0)
}

func (r *importTestJobRepo) UpdateJob(
	ctx context.Context,
	job Job,
) error {
	args := r.Called(ctx, job)
	if args.Error(0) == nil {
		r.job = job
	}
	return args.Error(0)
}

type importTestFailRepo struct {
	mock.Mock
	records []FailRecord
}

func (r *importTestFailRepo) Create(
	ctx context.Context,
	record FailRecord,
) error {
	args := r.Called(ctx, record)

	if args.Error(0) == nil {
		r.records = append(r.records, record)
	}

	return args.Error(0)
}

func (r *importTestFailRepo) GetByJobID(
	ctx context.Context,
	jobID uint,
) ([]FailRecord, error) {
	args := r.Called(ctx, jobID)

	if args.Get(0) == nil {
		return nil, args.Error(1)
	}

	return args.Get(0).([]FailRecord), args.Error(1)
}

type importTestContributorRepo struct {
	contributor.Repository
	mock.Mock

	created []contributor.Contributor
	lookups []string
}

func (r *importTestContributorRepo) GetContributorByGitHubUsername(
	ctx context.Context,
	username string,
) (*contributor.Contributor, error) {
	args := r.Called(ctx, username)

	r.lookups = append(r.lookups, username)

	if args.Get(0) == nil {
		return nil, args.Error(1)
	}

	return args.Get(0).(*contributor.Contributor), args.Error(1)
}

func (r *importTestContributorRepo) CreateContributor(
	ctx context.Context,
	c contributor.Contributor,
) (*contributor.Contributor, error) {
	args := r.Called(ctx, c)

	if args.Get(0) == nil {
		return nil, args.Error(1)
	}

	r.created = append(r.created, c)

	return args.Get(0).(*contributor.Contributor), args.Error(1)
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

			jobRepo.On(
				"GetJobByID",
				mock.Anything,
				uint(1),
			).Return(jobRepo.job, nil).Once()

			jobRepo.On(
				"UpdateStatus",
				mock.Anything,
				uint(1),
				Processing,
			).Return(nil).Once()

			jobRepo.On(
				"UpdateJob",
				mock.Anything,
				mock.Anything,
			).Return(nil).Once()

			failRepo := &importTestFailRepo{}
			failRepo.On(
				"Create",
				mock.Anything,
				mock.MatchedBy(func(record FailRecord) bool {
					return record.JobID == 1 &&
						record.ErrType == ErrTypeValidation
				}),
			).Return(nil).Times(3)

			contributorRepo := &importTestContributorRepo{}
			contributorRepo.On(
				"GetContributorByGitHubUsername",
				mock.Anything,
				"alice01",
			).Return(
				nil,
				contributor.ErrNotFoundGithubUsername,
			).Once()

			contributorRepo.On(
				"GetContributorByGitHubUsername",
				mock.Anything,
				"carol03",
			).Return(
				nil,
				contributor.ErrNotFoundGithubUsername,
			).Once()

			contributorRepo.On(
				"CreateContributor",
				mock.Anything,
				mock.MatchedBy(func(c contributor.Contributor) bool {
					return c.GitHubUsername == "alice01" &&
						c.GitHubID == 101 &&
						c.PrivacyMode == contributor.PrivacyModeReal
				}),
			).Return(
				&contributor.Contributor{ID: 1},
				nil,
			).Once()

			contributorRepo.On(
				"CreateContributor",
				mock.Anything,
				mock.MatchedBy(func(c contributor.Contributor) bool {
					return c.GitHubUsername == "carol03" &&
						c.GitHubID == 103 &&
						c.PrivacyMode == contributor.PrivacyModeAnonymous
				}),
			).Return(
				&contributor.Contributor{ID: 2},
				nil,
			).Once()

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
			jobRepo.AssertExpectations(t)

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
			failRepo.AssertExpectations(t)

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

			contributorRepo.AssertExpectations(t)
		})
	}
}
