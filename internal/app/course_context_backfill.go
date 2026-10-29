package app

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	controlcrypto "xzitpocket-control/internal/crypto"
)

// Course contexts uploaded before the app started reporting term/grade/college
// are backfilled from the user database: the course-upload audit row points at
// the student who uploaded the course, the identity holds their student number
// and the user row their college. The term comes from the upload instant.
var chinaLocation = time.FixedZone("CST", 8*3600)

// termForTime maps an instant to the zfsoft academic term the way the app does:
// August and later is the autumn term of that year, January still belongs to
// the autumn term, February to July is the spring term of the previous academic
// year. It returns the console term code (2026-2027-1) and its numeric parts.
func termForTime(at time.Time) (string, int, int) {
	local := at.In(chinaLocation)
	year, month := local.Year(), local.Month()
	academicYear, term := year, 1
	switch {
	case month >= time.August:
		academicYear, term = year, 1
	case month == time.January:
		academicYear, term = year-1, 1
	default:
		academicYear, term = year-1, 2
	}
	return strconv.Itoa(academicYear) + "-" + strconv.Itoa(academicYear+1) + "-" + strconv.Itoa(term), academicYear, term
}

var gradeLabels = []string{"大一上", "大一下", "大二上", "大二下", "大三上", "大三下", "大四上", "大四下"}

// gradeLabelFromStudentID derives 大一上… from the two-digit enrollment year in
// the student number (26… enrolled in 2026) and the academic term.
func gradeLabelFromStudentID(studentID string, academicYear, term int) string {
	studentID = strings.TrimSpace(studentID)
	if len(studentID) < 2 {
		return ""
	}
	enrollment, err := strconv.Atoi(studentID[:2])
	if err != nil {
		return ""
	}
	offset := (academicYear-(2000+enrollment))*2 + term
	if offset >= 1 && offset <= len(gradeLabels) {
		return gradeLabels[offset-1]
	}
	if offset > len(gradeLabels) {
		return "第" + strconv.Itoa(offset) + "学期"
	}
	return ""
}

// BackfillCourseContexts records a context for courses that were uploaded
// before the app sent one. It is idempotent: courses that already have any
// context are ignored.
func (a *App) BackfillCourseContexts(ctx context.Context) (int, error) {
	candidates, err := a.Store.CourseContextCandidates(ctx)
	if err != nil {
		return 0, err
	}
	if len(candidates) == 0 {
		return 0, nil
	}
	actors := make(map[string]courseContextActorInfo)
	type contextKey struct{ term, grade, college string }
	grouped := make(map[contextKey][]string)
	for _, candidate := range candidates {
		info, ok := actors[candidate.ActorID]
		if !ok {
			info = a.courseContextActor(ctx, candidate.ActorID)
			actors[candidate.ActorID] = info
		}
		if info.studentID == "" && info.college == "" {
			continue
		}
		termCode, academicYear, term := termForTime(candidate.CreatedAt)
		grade := gradeLabelFromStudentID(info.studentID, academicYear, term)
		key := contextKey{term: termCode, grade: grade, college: info.college}
		grouped[key] = append(grouped[key], candidate.Code)
	}
	written := 0
	now := time.Now().UTC()
	for key, codes := range grouped {
		if err := a.Store.UpsertCourseContexts(ctx, codes, key.term, key.grade, key.college, now); err != nil {
			return written, err
		}
		written += len(codes)
	}
	if written > 0 {
		a.Logger.Info("backfilled course contexts", "courses", written, "groups", len(grouped))
	}
	return written, nil
}

// courseContextActorInfo is the uploader data used for one context.
type courseContextActorInfo struct {
	studentID string
	college   string
}

// courseContextActor loads the uploader's student number and college. Missing
// rows are not an error: the course simply stays without a context.
func (a *App) courseContextActor(ctx context.Context, userID string) courseContextActorInfo {
	var info courseContextActorInfo
	if userID == "" {
		return info
	}
	if user, err := a.Store.GetUser(ctx, userID); err == nil {
		info.college = strings.TrimSpace(user.CollegeName)
	}
	identity, err := a.Store.GetIdentityByUser(ctx, userID, identityProvider)
	if errors.Is(err, sql.ErrNoRows) {
		return info
	}
	if err != nil {
		a.Logger.Warn("load identity for course context", "error", err, "user", userID)
		return info
	}
	if plain, err := controlcrypto.Decrypt(a.cfg().EncryptionKey, identity.StudentIDCiphertext); err == nil {
		info.studentID = strings.TrimSpace(plain)
	}
	return info
}
