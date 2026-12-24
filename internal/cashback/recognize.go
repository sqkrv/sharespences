// Screenshot-recognizer orchestration: the in-memory job store and the
// background run that turns uploaded attachments into a prefill draft.
// v1 adds NO write path — the job only produces the payloads the four
// existing endpoints already accept, and the SPA replays them on commit.
package cashback

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log"
	"runtime/debug"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/sqkrv/sharespences/internal/db"
	"github.com/sqkrv/sharespences/internal/vision"
)

const (
	// maxRecognitionImages bounds one job (2026-07-28).
	// Альфа routinely needs 3–4 screenshots per period; 10 is headroom.
	maxRecognitionImages = 10
	// recognitionTTL keeps a FINISHED job around for the review screen.
	// Running jobs are never evicted — their deadline bounds them.
	recognitionTTL = 30 * time.Minute
)

var (
	// ErrRecognitionBusy — one running job per user: recognition is
	// serialized on one backend and a job takes minutes, so a second
	// request would queue behind the first rather than run.
	ErrRecognitionBusy = errors.New("распознавание уже идёт — дождись окончания")
	// ErrRecognitionImages — the 1–10 screenshot bound.
	ErrRecognitionImages = errors.New("за раз можно распознать от 1 до 10 скриншотов")
)

// RecognitionJobDTO is the poll response. Draft appears only on done.
type RecognitionJobDTO struct {
	ID     uuid.UUID `json:"id"`
	Status string    `json:"status" enum:"running,done,failed,cancelled" doc:"cancelled = stopped before any screenshot was read; a job stopped later is done and its draft holds what was read"`
	Done   int       `json:"done" doc:"screenshots FINISHED so far — the in-flight one is not counted"`
	Total  int       `json:"total"`
	// Image is the 1-based screenshot being read right now (0 before the
	// first one starts). Done/Total alone leave a single-screenshot job
	// frozen at 0/1 for minutes; these fields are what shows it is alive.
	Image   int                  `json:"image,omitempty"`
	Pass    string               `json:"pass,omitempty" enum:"rows,slots" doc:"rows = the menu itself, slots = the follow-up header/footer read"`
	Attempt int                  `json:"attempt,omitempty" doc:"ladder rung, 1-based; >1 means the model failed to return JSON and the request is being escalated"`
	Reduced bool                 `json:"reduced,omitempty" doc:"this screenshot is being retried at reduced resolution after an out-of-memory answer"`
	Error   string               `json:"error,omitempty"`
	Draft   *RecognitionDraftDTO `json:"draft,omitempty"`
}

type recognitionJob struct {
	id        uuid.UUID
	userID    uuid.UUID
	status    string
	done      int
	total     int
	image     int
	pass      string
	attempt   int
	reduced   bool
	err       string
	draft     *RecognitionDraftDTO
	updatedAt time.Time

	cancelled bool               // the user asked to stop
	cancel    context.CancelFunc // set by the run once it has a context
	finished  chan struct{}      // closed when the job leaves "running"
}

// recognitionStore is the first mutable server state outside Postgres:
// in-memory, mutex-guarded, single-replica only. State is LOST on
// restart by design — a job is an ephemeral draft the user re-runs, and
// srv.Shutdown's 10 s grace could never outwait ~149 s/image anyway
// (documented behaviour, not an accident).
type recognitionStore struct {
	mu   sync.Mutex
	jobs map[uuid.UUID]*recognitionJob
	now  func() time.Time // test seam; nil = time.Now
}

func (s *recognitionStore) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// evictLocked drops terminal jobs past their TTL. Callers hold mu.
func (s *recognitionStore) evictLocked() {
	cutoff := s.clock().Add(-recognitionTTL)
	for id, j := range s.jobs {
		if j.status != "running" && j.updatedAt.Before(cutoff) {
			delete(s.jobs, id)
		}
	}
}

func (s *recognitionStore) start(userID uuid.UUID, total int) (*recognitionJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.jobs == nil {
		s.jobs = map[uuid.UUID]*recognitionJob{}
	}
	s.evictLocked()
	for _, j := range s.jobs {
		if j.userID == userID && j.status == "running" {
			return nil, ErrRecognitionBusy
		}
	}
	j := &recognitionJob{id: uuid.New(), userID: userID, status: "running", total: total, updatedAt: s.clock(), finished: make(chan struct{})}
	s.jobs[j.id] = j
	return j, nil
}

func (s *recognitionStore) get(userID, id uuid.UUID) (RecognitionJobDTO, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.evictLocked()
	j, ok := s.jobs[id]
	if !ok || j.userID != userID { // scoping never reveals which
		return RecognitionJobDTO{}, false
	}
	return RecognitionJobDTO{
		ID: j.id, Status: j.status, Done: j.done, Total: j.total,
		Image: j.image, Pass: j.pass, Attempt: j.attempt, Reduced: j.reduced,
		Error: j.err, Draft: j.draft,
	}, true
}

func (s *recognitionStore) progress(id uuid.UUID, done int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j, ok := s.jobs[id]; ok {
		j.done, j.updatedAt = done, s.clock()
	}
}

// phase records what the recognizer is doing right now (image is 1-based).
func (s *recognitionStore) phase(id uuid.UUID, image int, p vision.Progress) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j, ok := s.jobs[id]; ok {
		j.image, j.pass, j.attempt, j.reduced = image, p.Pass, p.Attempt, p.Reduced
		j.updatedAt = s.clock()
	}
}

func (s *recognitionStore) finish(id uuid.UUID, draft *RecognitionDraftDTO) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j, ok := s.jobs[id]; ok && j.status == "running" {
		j.status, j.draft, j.done, j.updatedAt = "done", draft, j.total, s.clock()
		j.image, j.pass, j.attempt, j.reduced = 0, "", 0, false // nothing is in flight any more
		close(j.finished)
	}
}

// fail ends a job that has no draft; status is "failed" or "cancelled".
func (s *recognitionStore) fail(id uuid.UUID, status, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j, ok := s.jobs[id]; ok && j.status == "running" {
		j.status, j.err, j.updatedAt = status, msg, s.clock()
		close(j.finished)
	}
}

// bind hands the run's cancel function to the job. A stop requested before
// the run got this far takes effect at once.
func (s *recognitionStore) bind(id uuid.UUID, cancel context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j, ok := s.jobs[id]; ok {
		j.cancel = cancel
		if j.cancelled {
			cancel()
		}
	}
}

// stop asks a job to end and returns the channel that closes once it has.
// Stopping a finished job changes nothing.
func (s *recognitionStore) stop(userID, id uuid.UUID) (<-chan struct{}, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok || j.userID != userID {
		return nil, false
	}
	j.cancelled = true
	if j.cancel != nil {
		j.cancel()
	}
	return j.finished, true
}

// StartRecognition validates ownership, snapshots the bank's catalog and
// aliases, and spawns the background run. All DB reads happen here in
// the request context — the goroutine touches only the disk store and
// the vision backend.
func (s *Service) StartRecognition(ctx context.Context, userID uuid.UUID, bankClientID int64, attachmentIDs []uuid.UUID) (RecognitionJobDTO, error) {
	if s.Vision == nil || s.ReadAttachmentFile == nil {
		return RecognitionJobDTO{}, vision.ErrUnavailable
	}
	if len(attachmentIDs) < 1 || len(attachmentIDs) > maxRecognitionImages {
		return RecognitionJobDTO{}, ErrRecognitionImages
	}
	client, err := s.Q.GetBankClientForUser(ctx, db.GetBankClientForUserParams{ID: bankClientID, UserID: userID})
	if err != nil {
		return RecognitionJobDTO{}, notFound(err)
	}
	for _, id := range attachmentIDs {
		if _, err := s.Q.GetAttachmentForUser(ctx, db.GetAttachmentForUserParams{ID: id, UserID: &userID}); err != nil {
			return RecognitionJobDTO{}, notFound(err)
		}
	}
	catalogRows, err := s.Q.ListBankCategories(ctx, db.ListBankCategoriesParams{BankID: client.BankID, UserID: userID})
	if err != nil {
		return RecognitionJobDTO{}, err
	}
	catalog := make([]CatalogRow, 0, len(catalogRows))
	titles := make([]string, 0, len(catalogRows))
	for _, r := range catalogRows {
		catalog = append(catalog, CatalogRow{ID: r.ID, Title: r.Title, CanonicalCategoryID: r.CanonicalCategoryID, Kind: OfferKind(r.Kind)})
		titles = append(titles, r.Title)
	}
	aliasRows, err := s.Q.ListAliasesForBank(ctx, db.ListAliasesForBankParams{BankID: client.BankID, UserID: userID})
	if err != nil {
		return RecognitionJobDTO{}, err
	}
	aliases := make([]Alias, 0, len(aliasRows))
	for _, a := range aliasRows {
		aliases = append(aliases, Alias{CanonicalCategoryID: a.CanonicalCategoryID, RawTitle: a.RawTitle})
	}

	job, err := s.recognitions.start(userID, len(attachmentIDs))
	if err != nil {
		return RecognitionJobDTO{}, err
	}
	// The other banks' names let the draft warn only when the screenshots
	// positively look like a DIFFERENT bank — an unreadable guess stays
	// silent (see mismatchedBank). Read here, in the request context.
	var otherBanks []string
	if banks, err := s.Q.ListBanks(ctx); err == nil {
		for _, b := range banks {
			if b.ID != client.BankID {
				otherBanks = append(otherBanks, b.Name)
			}
		}
	}

	go s.runRecognition(job.id, attachmentIDs, titles, catalog, aliases, client.BankName, otherBanks)
	return RecognitionJobDTO{ID: job.id, Status: job.status, Total: job.total}, nil
}

// GetRecognition returns the job for polling; a foreign or expired job
// is a plain 404.
func (s *Service) GetRecognition(userID, id uuid.UUID) (RecognitionJobDTO, error) {
	dto, ok := s.recognitions.get(userID, id)
	if !ok {
		return RecognitionJobDTO{}, ErrNotFound
	}
	return dto, nil
}

// CancelRecognition stops a running job and waits for it to end, so the
// answer already carries what was read and the next job is not refused as
// busy.
func (s *Service) CancelRecognition(ctx context.Context, userID, id uuid.UUID) (RecognitionJobDTO, error) {
	finished, ok := s.recognitions.stop(userID, id)
	if !ok {
		return RecognitionJobDTO{}, ErrNotFound
	}
	select {
	case <-finished:
	case <-ctx.Done():
		return RecognitionJobDTO{}, ctx.Err()
	}
	return s.GetRecognition(userID, id)
}

const (
	noteUnreadable  = "не удалось прочитать"
	noteCancelled   = "распознавание остановлено"
	noteUnavailable = "распознавание стало недоступно"
)

// runRecognition is the background job body. Its deadline derives from
// the ladder (images × vision.MaxImageBudget) — never a hand-picked
// number. A screenshot that could not be read is skipped with a note, like
// an undecodable one; a stop or an unreachable backend skips the rest too.
// The job fails only when nothing at all was read: the review screen names
// every skipped screenshot before it shows the menu.
func (s *Service) runRecognition(jobID uuid.UUID, attachmentIDs []uuid.UUID, titles []string, catalog []CatalogRow, aliases []Alias, bankName string, otherBanks []string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(len(attachmentIDs))*vision.MaxImageBudget())
	defer cancel()
	s.recognitions.bind(jobID, cancel)
	// This is the only goroutine the app starts per request, and chi's
	// Recoverer covers request goroutines only — an unrecovered panic here
	// takes the whole process down for every user. Everything below runs on
	// user-supplied bytes through third-party image decoders, so contain it:
	// the job fails, the process lives. The panic value stays in the log; the
	// user gets the same wording as any other failed read.
	defer func() {
		if r := recover(); r != nil {
			log.Printf("recognition %s panicked: %v\n%s", jobID, r, debug.Stack())
			s.recognitions.fail(jobID, "failed", "не удалось распознать скриншоты — заполни период вручную")
		}
	}()
	rec := vision.NewRecognizer(s.Vision)

	// One screenshot takes minutes on the reference model, so a per-image
	// counter alone reads as «hung» (and a single-screenshot job never
	// moves at all). Mirror the recognizer's own phase into the job.
	current := 0
	rec.OnProgress = func(p vision.Progress) { s.recognitions.phase(jobID, current, p) }

	// Dedup is sha256 of the raw upload bytes: it catches the real
	// in-job case (the same file picked twice). The corpus «twins» are
	// re-exports with different bytes — those cost one redundant
	// inference and then collapse in the title merge, which is fine.
	seen := map[[sha256.Size]byte]int{}
	images := make([]RecognizedImage, 0, len(attachmentIDs))
	anyRead := false
	restNote := "" // set once the remaining screenshots will not be read
	failStatus, failMsg := "", ""
	for i, attID := range attachmentIDs {
		ri := RecognizedImage{AttachmentID: attID, SkipNote: restNote}
		if restNote != "" {
			images = append(images, ri)
			continue
		}
		current = i + 1
		raw, err := s.readAttachment(attID)
		switch {
		case err != nil:
			ri.SkipNote = "файл вложения не найден"
		default:
			sum := sha256.Sum256(raw)
			if first, dup := seen[sum]; dup {
				ri.SkipNote = fmt.Sprintf("дубликат скриншота %d", first)
				break
			}
			seen[sum] = i + 1
			reading, err := rec.Read(ctx, raw, titles)
			// Rows come back even when the job was stopped during the
			// follow-up count.
			if err == nil || reading.Screen.ScreenType != "" {
				ri.Reading, anyRead = &reading, true
			}
			switch {
			case err == nil:
			case errors.Is(err, vision.ErrBadImage):
				ri.SkipNote = "не удалось декодировать изображение (HEIC и PDF не распознаются)"
			case errors.Is(ctx.Err(), context.Canceled):
				restNote = noteCancelled
				failStatus, failMsg = "cancelled", "распознавание остановлено, ни один скриншот не прочитан"
			default:
				// The raw error is a developer diagnostic and can name the
				// backend's own address; it belongs in the log, never in a
				// field the client polls. Two rules meet here: user-facing
				// text is Russian, and nothing about the deployment reaches
				// a user.
				log.Printf("recognition %s: screenshot %d: %v", jobID, i+1, err)
				ri.SkipNote = noteUnreadable
				failStatus, failMsg = "failed", "не удалось распознать скриншоты — заполни период вручную"
				if errors.Is(err, vision.ErrUnavailable) || ctx.Err() != nil {
					restNote = noteUnavailable
					failMsg = "распознавание сейчас недоступно — попробуй позже или заполни период вручную"
				}
			}
			if restNote != "" && ri.Reading == nil {
				ri.SkipNote = restNote
			}
		}
		images = append(images, ri)
		s.recognitions.progress(jobID, i+1)
	}
	if !anyRead && failStatus != "" {
		s.recognitions.fail(jobID, failStatus, failMsg)
		return
	}
	draft := BuildDraft(images, catalog, aliases, bankName, otherBanks)
	s.recognitions.finish(jobID, &draft)
}

func (s *Service) readAttachment(id uuid.UUID) ([]byte, error) {
	f, err := s.ReadAttachmentFile(id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(f)
}
