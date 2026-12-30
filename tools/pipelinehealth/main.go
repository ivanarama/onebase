// pipelinehealth provides a fast, read-only operational check of the
// maintenance queue. It deliberately does not replace the mutation-time
// GraphQL proof in the pipeline skills.
package main

import (
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ivantit66/onebase/internal/pridentity"
	"github.com/ivantit66/onebase/internal/reviewrouting"
	"golang.org/x/text/encoding/charmap"
)

var (
	completionLine    = regexp.MustCompile(`(?m)^<!-- pp:head-reviewed ([0-9a-f]{40}) review-comment=([0-9]+) claim=([0-9]+) epoch-sha256=([0-9a-f]{64}) -->$`)
	claimLine         = regexp.MustCompile(`(?m)^<!-- pp:review-claim ([0-9a-f]{40}) review-comment=([0-9]+) epoch-sha256=([0-9a-f]{64}) -->$`)
	displayRepair     = regexp.MustCompile(`(?m)^<!-- pp:display-repair comment=([0-9]+) -->$`)
	baseSyncIntent    = regexp.MustCompile(`(?m)^<!-- pp:base-sync-intent from=([0-9a-f]{40}) base=([0-9a-f]{40}) review-comment=([0-9]+) claim=([0-9]+) completion=([0-9]+) ship-event=([A-Za-z0-9_=-]+) previous=([0-9]+|none) -->$`)
	baseSyncDone      = regexp.MustCompile(`(?m)^<!-- pp:base-sync-done intent=([0-9]+) from=([0-9a-f]{40}) to=([0-9a-f]{40}) base=([0-9a-f]{40}) previous=([0-9]+|none) ship-event=([A-Za-z0-9_=-]+) -->$`)
	baseSyncV1Abort   = regexp.MustCompile(`(?m)^<!-- pp:base-sync-v1-aborted intent=([0-9]+) head=([0-9a-f]{40}) reason=commit-before-intent -->$`)
	reviewMarkerLine  = regexp.MustCompile(`(?m)^<!-- pp:review pp:tail=[0-9]+ -->$`)
	reviewedSHALine   = regexp.MustCompile(`(?m)^Reviewed-SHA: ([0-9a-f]{40})$`)
	reviewOutcomeLine = regexp.MustCompile(`(?m)^Outcome-Label: (reviewed|changes-requested|needs-decision)$`)
	triageRouteClaim  = regexp.MustCompile(`(?m)^<!-- pp:triage-route-claim fingerprint-sha256=([0-9a-f]{64}) owner=[0-9a-fA-F-]{36} -->$`)
	triageRouteRecord = regexp.MustCompile(`(?m)(^pp-triage-route-v1\nissue=([0-9]+)\nissue-updated=[^\n]+\ntitle-sha256=[0-9a-f]{64}\nbody-sha256=[0-9a-f]{64}\nanalysis-sha256=[0-9a-f]{64}\ncomments-sha256=[0-9a-f]{64}\nlabels-sha256=[0-9a-f]{64}\nevents-watermark=(?:[0-9]+|none)\nclass=(?:bug|enhancement|question|documentation)\nroute=(ready-fix|needs-decision)\nmanual=(?:true|false)\nreply=(required|none)\n)`)
	triageRouteLabels = regexp.MustCompile(`(?m)^<!-- pp:triage-route-labels claim=([0-9]+) fingerprint-sha256=([0-9a-f]{64}) .+ -->$`)
	triageAuthorReply = regexp.MustCompile(`(?m)^<!-- pp:triage-author-reply claim=([0-9]+) fingerprint-sha256=([0-9a-f]{64}) -->$`)
	triageRouteDone   = regexp.MustCompile(`(?m)^<!-- pp:triage-route-done claim=([0-9]+) fingerprint-sha256=([0-9a-f]{64}) -->$`)
	triageRouteVoid   = regexp.MustCompile(`(?m)^<!-- pp:triage-route-void claim=([0-9]+) -->$`)
)

type apiUser struct {
	Login string `json:"login"`
}

type apiLabel struct {
	Name string `json:"name"`
}

type apiComment struct {
	// Only the GraphQL reader sets this; updated_at retains its original value.
	lastEditedAt *string
	ID           int64   `json:"id"`
	CreatedAt    string  `json:"created_at"`
	UpdatedAt    string  `json:"updated_at"`
	User         apiUser `json:"user"`
	Body         string  `json:"body"`
}

type apiPull struct {
	// Set only by the complete stable GraphQL epoch reader, never REST/JSON.
	FullCurrentReview      bool           `json:"-"`
	NodeID                 string         `json:"node_id"`
	CrossRepository        *bool          `json:"-"`
	ExpectedBaseRepository *apiRepository `json:"-"`
	Number                 int            `json:"number"`
	Title                  string         `json:"title"`
	Body                   string         `json:"body"`
	HTMLURL                string         `json:"html_url"`
	CreatedAt              string         `json:"created_at"`
	UpdatedAt              string         `json:"updated_at"`
	State                  string         `json:"state"`
	Draft                  bool           `json:"draft"`
	Head                   struct {
		SHA  string         `json:"sha"`
		Ref  string         `json:"ref"`
		Repo *apiRepository `json:"repo"`
	} `json:"head"`
	Base struct {
		Ref  string         `json:"ref"`
		SHA  string         `json:"sha"`
		Repo *apiRepository `json:"repo"`
	} `json:"base"`
	Labels   []apiLabel   `json:"labels"`
	Comments []apiComment `json:"-"`
	// HeadParents holds the parent SHAs of the head commit. An automatic
	// base-sync always leaves a merge commit; an ordinary FIX push leaves a
	// single-parent commit. Without this the integration lane cannot be told
	// apart from a normal review round.
	HeadParents []string `json:"head_parents,omitempty"`
}

type apiIssue struct {
	Number       int          `json:"number"`
	Title        string       `json:"title"`
	Body         string       `json:"body"`
	HTMLURL      string       `json:"html_url"`
	CreatedAt    string       `json:"created_at"`
	UpdatedAt    string       `json:"updated_at"`
	State        string       `json:"state"`
	PullRequest  any          `json:"pull_request"`
	CommentCount int          `json:"comments"`
	Labels       []apiLabel   `json:"labels"`
	Thread       []apiComment `json:"thread,omitempty"`
}

type candidate struct {
	PRIdentity     *pridentity.PRIdentityV1 `json:"pr_identity,omitempty"`
	IdentitySHA256 string                   `json:"identity_sha256,omitempty"`
	BaseRefOID     string                   `json:"base_ref_oid,omitempty"`
	Number         int                      `json:"number"`
	Title          string                   `json:"title"`
	URL            string                   `json:"url"`
	Head           string                   `json:"head"`
	// EligibilityDigest is a 160-bit prefix of a versioned SHA-256 snapshot.
	// It reserves an issue in the scheduler; it is never mutation authority.
	EligibilityDigest string `json:"eligibility_digest,omitempty"`
	Depth             int    `json:"review_depth"`
	Stage             string `json:"stage"`
	Priority          int    `json:"priority"`
	PrioritySource    string `json:"priority_source"`
	UpdatedAt         string `json:"updated_at"`
	IntegrationAt     string `json:"-"`
	// BaseSyncCandidate описывает КАНДИДАТА на механический переход base-sync:
	// двухродительскую форму HEAD и данные для проверок. Заполняется только для
	// такой формы коммита; у обычного раунда доработки его нет.
	BaseSyncCandidate *baseSyncCandidate `json:"base_sync_candidate,omitempty"`
}

// reviewPairState — насколько согласована committed-пара ревью исходной версии
// ветки. Снимок проверяет только то, что видно в комментариях: существование
// каждой части пары, совпадение SHA, идентификаторов и epoch между ними, а
// также доверенность и неизменённость самих комментариев. Server-ordered epoch
// по timeline снимок не восстанавливает — это остаётся потребителю.
type reviewPairState string

const (
	reviewPairConsistent         reviewPairState = "consistent"
	reviewPairMissing            reviewPairState = "missing"
	reviewPairClaimMissing       reviewPairState = "claim_missing"
	reviewPairClaimEpochMismatch reviewPairState = "claim_epoch_mismatch"
	reviewPairReviewMissing      reviewPairState = "review_missing"
	reviewPairReviewUntrusted    reviewPairState = "review_untrusted"
	reviewPairSHAMismatch        reviewPairState = "review_sha_mismatch"
	reviewPairOutcomeNotReviewed reviewPairState = "outcome_not_reviewed"
)

// reviewPairEvidence — то, что снимок нашёл про ревью исходной версии ветки.
// Вердикт (OutcomeLabel) заполняется ТОЛЬКО при state=consistent: непроверенная
// пара отдаётся идентификаторами без вердикта, чтобы её нельзя было принять за
// готовое доказательство.
type reviewPairEvidence struct {
	State         reviewPairState `json:"state"`
	SHA           string          `json:"sha,omitempty"`
	ReviewComment int64           `json:"review_comment,omitempty"`
	Claim         int64           `json:"claim,omitempty"`
	Epoch         string          `json:"epoch_sha256,omitempty"`
	Outcome       string          `json:"outcome_label,omitempty"`
}

// baseSyncCandidate — КАНДИДАТ на механический переход base-sync, а не его
// доказательство. Снимок сообщает форму коммита и найденные данные; полностью
// доказанным переход становится только после проверок, которые снимку
// недоступны: предок base в текущем main, побайтовый пересчёт слияния,
// обязательный CI на точном to и server-ordered epoch по timeline. Их список
// отдаётся полем ConsumerMustVerify, чтобы граница ответственности читалась
// машиной, а не подразумевалась.
//
// Опубликованные маркеры pp:base-sync-intent/done пересказывают ту же форму
// коммита; opt-in путь base_sync_merge их намеренно не публикует, поэтому
// кандидат существует и без них, а их отсутствие само по себе ничего не
// доказывает.
type baseSyncCandidate struct {
	From                string              `json:"from"`
	Base                string              `json:"base"`
	To                  string              `json:"to"`
	Source              string              `json:"source"`
	FromReview          *reviewPairEvidence `json:"from_review,omitempty"`
	CurrentHeadReviewed bool                `json:"current_head_reviewed"`
	ConsumerMustVerify  []string            `json:"consumer_must_verify"`
}

type finding struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	PR       int    `json:"pr,omitempty"`
	Issue    int    `json:"issue,omitempty"`
	Message  string `json:"message"`
}

type report struct {
	TailBacklog                      *tailBacklogHealth            `json:"tail_backlog,omitempty"`
	SourceGraphQLUsage               *sourceGraphQLUsage           `json:"source_graphql_usage,omitempty"`
	IdentityInventoryVersion         int                           `json:"identity_inventory_version,omitempty"`
	IdentityAuthority                string                        `json:"identity_authority,omitempty"`
	IdentityV2Enabled                *bool                         `json:"identity_v2_enabled,omitempty"`
	RoutingObservation               *routingObservation           `json:"routing_observation,omitempty"`
	ReviewRoutingContract            *routingContract              `json:"review_routing_contract,omitempty"`
	FixBridgeContract                *routingPurposeContract       `json:"fix_bridge_contract,omitempty"`
	FixExecutionContract             *routingPurposeContract       `json:"fix_execution_contract,omitempty"`
	PositiveReviewContract           *routingPurposeContract       `json:"positive_review_contract,omitempty"`
	PositiveMergeCandidates          *[]routingFixCandidate        `json:"positive_merge_candidates,omitempty"`
	TechnicalFixCandidates           *[]routingFixCandidate        `json:"technical_fix_candidates,omitempty"`
	TechnicalFixStartCandidates      *[]routingStartCandidate      `json:"technical_fix_start_candidates,omitempty"`
	TechnicalFixProgressCandidates   *[]routingProgressCandidate   `json:"technical_fix_progress_candidates,omitempty"`
	TechnicalFixSettlementCandidates *[]routingSettlementCandidate `json:"technical_fix_settlement_candidates,omitempty"`
	TechnicalWaiting                 *[]candidate                  `json:"technical_waiting,omitempty"`
	EngineeringWaiting               *[]candidate                  `json:"engineering_waiting,omitempty"`
	State                            string                        `json:"state"`
	Summary                          string                        `json:"summary"`
	Scope                            string                        `json:"scope"`
	Scheduler                        string                        `json:"scheduler"`
	Checked                          int                           `json:"checked"`
	IssuesChecked                    int                           `json:"issues_checked"`
	ReviewCandidates                 []candidate                   `json:"review_candidates"`
	// ReviewDispatchCandidates is a wake-up hint, never a mutation allowlist.
	ReviewDispatchCandidates []candidate `json:"review_dispatch_candidates"`
	ReviewBacklog            []candidate `json:"review_backlog"`
	ContentReviewCandidates  []candidate `json:"content_review_candidates"`
	// ParallelReviewCandidates are ordinary native REVIEW targets that may run
	// beside an integration-review owner. They never authorize another MERGE or
	// an integration/full-skill fallback target.
	ParallelReviewCandidates []candidate `json:"parallel_review_candidates"`
	ReviewedWaitingShip      []candidate `json:"reviewed_waiting_ship"`
	IntegrationOwner         *candidate  `json:"integration_owner,omitempty"`
	MergeCandidates          []candidate `json:"merge_candidates"`
	MergeExecutable          []candidate `json:"merge_executable"`
	PlanCandidates           []candidate `json:"plan_candidates"`
	FixCandidates            []candidate `json:"fix_candidates"`
	HumanWaiting             []candidate `json:"human_waiting"`
	Findings                 []finding   `json:"findings"`
}

func main() {
	repo := flag.String("repo", "ivanarama/onebase", "GitHub repository")
	owner := flag.String("owner", "ivanarama", "trusted pipeline account")
	contract := flag.String("contract", ".claude/skills/review-queue/SKILL.md", "active REVIEW contract")
	fixture := flag.String("prs", "", "read a JSON fixture instead of GitHub")
	issueFixture := flag.String("issues", "", "read an issue JSON fixture instead of GitHub")
	transport := flag.String("transport", "graphql", "GitHub read transport: graphql or rest")
	cacheDir := flag.String("cache-dir", os.Getenv("PIPELINEHEALTH_CACHE_DIR"), "persistent GitHub REST cache directory (default: user cache directory)")
	asJSON := flag.Bool("json", false, "print machine-readable JSON")
	tailBacklog := flag.String("tail-backlog", "", "attach a local tail-backlog JSON snapshot for diagnostics")
	technicalHandoff := flag.Bool("technical-handoff", false, "enable paired read-only review-routing-v1 diagnostics; no mutation authority")
	routingMaxAttempts := flag.Int64("routing-max-attempts", 2, "current finite lifetime technical FIX limit, from1 to16")
	routingInspect := flag.Int("routing-inspect", 0, "read one PR's complete typed history without queue election or mutation authority")
	routingPositive := flag.String("routing-positive-purpose", "", "with routing-inspect: require positive merge or tail source; read-only")
	identityInventory := flag.Bool("pr-identity", false, "separate read-only PR identity inventory; no v2 mutation authority")
	baseRepositoryID := flag.String("base-repository-id", "", "expected GraphQL repository ID (required with offline identity fixtures)")
	sourceBudget := flag.Int64("source-graphql-budget", 0, "optional finite point allowance for source-graphql-cost-v1")
	sourceNonce := flag.String("source-graphql-nonce", "", "optional32-character hex caller nonce for source-graphql-cost-v1")
	flag.Parse()
	if *tailBacklog != "" && (!*asJSON || *routingInspect != 0) {
		fail(fmt.Errorf("-tail-backlog requires the full JSON report"))
	}
	var sourceMeter *sourceGraphQLMeter
	sourceOptIn := false
	flag.Visit(func(value *flag.Flag) {
		if value.Name == "source-graphql-budget" || value.Name == "source-graphql-nonce" {
			sourceOptIn = true
		}
	})
	if sourceOptIn {
		if !*asJSON || *transport != "graphql" || *fixture != "" || *issueFixture != "" || *routingInspect != 0 || *identityInventory {
			fail(fmt.Errorf("source GraphQL cost requires live full GraphQL JSON report, without fixtures or separate inspections"))
		}
		var costErr error
		sourceMeter, costErr = newSourceGraphQLMeter(*sourceBudget, *sourceNonce, *repo, *owner, *contract)
		if costErr != nil {
			fail(costErr)
		}
	}
	if *identityInventory && *technicalHandoff {
		fail(fmt.Errorf("PR identity inventory and technical handoff are separate read-only views"))
	}
	if !*identityInventory && *baseRepositoryID != "" {
		fail(fmt.Errorf("-base-repository-id requires -pr-identity"))
	}
	if *identityInventory && *routingInspect != 0 {
		fail(fmt.Errorf("PR identity inventory cannot be combined with routing inspection"))
	}
	if *identityInventory {
		for _, path := range []string{*fixture, *issueFixture} {
			if path != "" {
				if err := validateIdentityFixture(path); err != nil {
					fail(err)
				}
			}
		}
	}
	if *routingPositive != "" && (*routingInspect == 0 || *routingPositive != "merge" && *routingPositive != "tail") {
		fail(fmt.Errorf("routing-positive-purpose requires routing-inspect and merge or tail"))
	}
	if *routingInspect != 0 {
		if *routingInspect < 1 || int64(*routingInspect) > 2147483647 {
			fail(fmt.Errorf("routing-inspect requires a positive portable PR number"))
		}
		value, inspectionErr := inspectRouting(*repo, *owner, *fixture, *routingInspect, *routingPositive)
		if *asJSON {
			encoder := json.NewEncoder(os.Stdout)
			encoder.SetEscapeHTML(false)
			if err := encoder.Encode(value); err != nil {
				fail(err)
			}
		} else {
			if _, err := fmt.Fprintf(os.Stdout, "routing inspection #%d: depth=%v, error=%v; mutation_authorized=false\n", *routingInspect, value["verified_depth"], value["error"]); err != nil {
				fail(err)
			}
		}
		if inspectionErr != nil {
			os.Exit(1)
		}
		return
	}

	selectedTransport := strings.ToLower(strings.TrimSpace(*transport))
	var prs []apiPull
	var issues []apiIssue
	var err error
	switch selectedTransport {
	case "graphql":
		client := newGHPipelineGraphQLClient()
		client.sourceCost = sourceMeter
		client.strictIdentity = *identityInventory
		prs, issues, err = loadPipelineInputsGraphQL(client, *repo, *owner, *fixture, *issueFixture)
	case "rest":
		var github *githubRESTClient
		if *fixture == "" {
			var resolvedCacheDir string
			resolvedCacheDir, err = resolveCacheDir(*cacheDir)
			if err == nil {
				github, err = newGitHubRESTClient(resolvedCacheDir)
				if err == nil {
					github.strictIdentity = *identityInventory
				}
			}
		}
		if err == nil {
			prs, err = loadPulls(github, *repo, *owner, *fixture)
			if err == nil && *identityInventory && *fixture == "" {
				var expected apiRepository
				err = github.getJSON("repos/"+*repo, &expected)
				if err == nil {
					for i := range prs {
						prs[i].ExpectedBaseRepository = &expected
					}
				}
			}
		}
		if err == nil {
			issues, err = loadIssues(github, *repo, *issueFixture, *fixture != "")
		}
	default:
		err = fmt.Errorf("unknown GitHub transport %q; expected graphql or rest", *transport)
	}
	if err != nil {
		sourceGraphQLFailure(sourceMeter, err)
	}
	var routing *routingContext
	if *technicalHandoff {
		if selectedTransport != "graphql" || *routingMaxAttempts < 1 || *routingMaxAttempts > 16 {
			fail(fmt.Errorf("technical handoff requires GraphQL and an explicit lifetime limit from1 to16"))
		}
		client := newGHPipelineGraphQLClient()
		client.sourceCost = sourceMeter
		routing = prepareRoutingWithClient(client, prs, *repo, *owner, *contract, *fixture, *routingMaxAttempts)
	}
	analysisPulls := prs
	var identities map[int]inventoryIdentity
	var identityFindings []finding
	if *identityInventory {
		analysisPulls, identities, identityFindings = prepareIdentityInventory(prs, *repo, *baseRepositoryID)
	}
	result := analyzeWithRouting(analysisPulls, *owner, routing)
	if *tailBacklog != "" {
		result.TailBacklog = readTailBacklog(*tailBacklog, *repo, time.Now())
	}
	result.Checked = len(prs)
	result.Findings = append(result.Findings, identityFindings...)
	if selectedTransport == "graphql" {
		result.Scope = "complete GraphQL queue snapshot; mutation gates remain independent GraphQL proofs"
	} else {
		result.Scope = "conditional REST queue snapshot; mutation gates remain GraphQL"
	}
	analyzeIssues(&result, issues, prs, *owner)
	if *identityInventory {
		attachIdentityInventory(&result, identities)
	}
	checkContract(&result, *contract)
	result.finish()
	if sourceMeter != nil {
		complete := routing == nil || routing.complete && routing.readersErr == nil && routing.positiveReadersErr == nil
		usage := sourceMeter.receipt(complete)
		if !usage.Complete {
			sourceGraphQLFailure(sourceMeter, fmt.Errorf("full source GraphQL cost proof is incomplete: %s", usage.Reason))
		}
		result.SourceGraphQLUsage = &usage
	}

	if *asJSON {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(result); err != nil {
			fail(err)
		}
	} else {
		printReport(os.Stdout, result)
	}
	if result.State == "red" {
		os.Exit(1)
	}
}

func fail(err error) {
	_, _ = fmt.Fprintf(os.Stderr, "pipelinehealth: %v\n", err)
	os.Exit(2)
}

func loadPulls(github *githubRESTClient, repo, trustedOwner, fixture string) ([]apiPull, error) {
	if fixture != "" {
		data, err := os.ReadFile(fixture)
		if err != nil {
			return nil, err
		}
		var prs []apiPull
		if err := json.Unmarshal(data, &prs); err != nil {
			return nil, fmt.Errorf("decode fixture: %w", err)
		}
		return prs, nil
	}

	if github == nil {
		return nil, fmt.Errorf("GitHub REST client is required outside fixture mode")
	}
	prs, err := getAllPages[apiPull](github,
		"repos/"+repo+"/pulls?state=open&per_page=100&sort=created&direction=asc")
	if err != nil {
		return nil, fmt.Errorf("list pull requests: %w", err)
	}

	// Comments are independent reads. A small pool keeps an interactive health
	// refresh fast while avoiding a burst of one request per PR.
	jobs := make(chan int)
	errs := make(chan error, len(prs))
	var wg sync.WaitGroup
	workers := 6
	if len(prs) < workers {
		workers = len(prs)
	}
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				path := fmt.Sprintf("repos/%s/issues/%d/comments?per_page=100", repo, prs[index].Number)
				comments, err := getAllPages[apiComment](github, path)
				if err != nil {
					errs <- fmt.Errorf("comments for PR #%d: %w", prs[index].Number, err)
					continue
				}
				prs[index].Comments = comments
				if !needsHeadParents(prs[index], trustedOwner) {
					continue
				}
				var commitResponse struct {
					Parents []struct {
						SHA string `json:"sha"`
					} `json:"parents"`
				}
				commit := fmt.Sprintf("repos/%s/commits/%s", repo, prs[index].Head.SHA)
				if err := github.getJSON(commit, &commitResponse); err != nil {
					errs <- fmt.Errorf("head parents for PR #%d: %w", prs[index].Number, err)
					continue
				}
				for _, parent := range commitResponse.Parents {
					prs[index].HeadParents = append(prs[index].HeadParents, parent.SHA)
				}
			}
		}()
	}
	for index := range prs {
		jobs <- index
	}
	close(jobs)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return prs, nil
}

func loadIssues(github *githubRESTClient, repo, fixture string, skipLive bool) ([]apiIssue, error) {
	if fixture != "" {
		data, err := os.ReadFile(fixture)
		if err != nil {
			return nil, err
		}
		var issues []apiIssue
		if err := json.Unmarshal(data, &issues); err != nil {
			return nil, fmt.Errorf("decode issue fixture: %w", err)
		}
		return issues, nil
	}
	// A PR fixture must remain a fully offline diagnostic input. Callers that
	// want both fixture kinds pass -prs and -issues together.
	if skipLive {
		return []apiIssue{}, nil
	}

	if github == nil {
		return nil, fmt.Errorf("GitHub REST client is required outside fixture mode")
	}
	all, err := getAllPages[apiIssue](github,
		"repos/"+repo+"/issues?state=open&per_page=100&sort=created&direction=asc")
	if err != nil {
		return nil, fmt.Errorf("list issues: %w", err)
	}
	issues := make([]apiIssue, 0, len(all))
	for _, issue := range all {
		if issue.PullRequest == nil {
			issues = append(issues, issue)
		}
	}

	jobs := make(chan int)
	errs := make(chan error, len(issues))
	var wg sync.WaitGroup
	workers := 6
	if len(issues) < workers {
		workers = len(issues)
	}
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				if issues[index].CommentCount == 0 {
					continue
				}
				path := fmt.Sprintf("repos/%s/issues/%d/comments?per_page=100", repo, issues[index].Number)
				comments, err := getAllPages[apiComment](github, path)
				if err != nil {
					errs <- fmt.Errorf("comments for issue #%d: %w", issues[index].Number, err)
					continue
				}
				issues[index].Thread = comments
			}
		}()
	}
	for index := range issues {
		jobs <- index
	}
	close(jobs)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return issues, nil
}

func analyze(prs []apiPull, owner string) report {
	return analyzeWithRouting(prs, owner, nil)
}

func analyzeWithRouting(prs []apiPull, owner string, routing *routingContext) report {
	result := report{
		State: "green", Scope: "read-only queue snapshot; mutation gates remain GraphQL",
		Scheduler: "two-lane-safety-priority-aging-depth-number", Checked: len(prs),
		ReviewCandidates: []candidate{}, ReviewDispatchCandidates: []candidate{}, ContentReviewCandidates: []candidate{}, ParallelReviewCandidates: []candidate{},
		ReviewBacklog: []candidate{}, ReviewedWaitingShip: []candidate{}, MergeCandidates: []candidate{}, MergeExecutable: []candidate{}, PlanCandidates: []candidate{}, FixCandidates: []candidate{},
		HumanWaiting: []candidate{}, Findings: []finding{},
	}
	if routing != nil {
		routing.attach(&result)
	}
	now := time.Now().UTC()
	for _, pr := range prs {
		if pr.State != "open" || pr.Base.Ref != "main" {
			continue
		}
		sort.Slice(pr.Comments, func(i, j int) bool {
			if pr.Comments[i].CreatedAt == pr.Comments[j].CreatedAt {
				return pr.Comments[i].ID < pr.Comments[j].ID
			}
			return pr.Comments[i].CreatedAt < pr.Comments[j].CreatedAt
		})
		labels := labelSet(pr.Labels)
		if labels["manual"] {
			continue
		}
		depth := reviewDepth(pr.Comments, owner)
		priority, prioritySource := queuePriority(labels, pr.CreatedAt, now)
		item := candidate{Number: pr.Number, Title: pr.Title, URL: pr.HTMLURL, Head: pr.Head.SHA, Depth: depth, Stage: "review", Priority: priority, PrioritySource: prioritySource, UpdatedAt: pr.UpdatedAt}
		if routing != nil && routing.consume(&result, pr, item, labels) {
			continue
		}
		if routing == nil && legacyRoutingHistory(pr.Comments, owner) {
			// Disabling the paired reader cannot erase a spent typed attempt.
			// Unknown actors also retain the barrier; ordinary foreign markers
			// and unrelated ghost comments remain ordinary legacy input.
			item.Stage = "engineering-recovery"
			result.HumanWaiting = append(result.HumanWaiting, item)
			result.add("yellow", "routing_disabled_history", pr.Number,
				"typed routing history requires its paired reader; unknown actors never authorize legacy fallback")
			continue
		}
		currentCompletions, latestCompletion, latestOverride := currentProtocolState(pr.Comments, owner, pr.Head.SHA)
		legacySourceReviewed := false
		if headIsBaseSyncMerge(pr) {
			// Completion markers include negative outcomes and incomplete publications.
			// Only a complete positive transaction proves the content source.
			sourceReview := matchReviewPair(pr.Comments, owner, pr.HeadParents[0], false)
			legacySourceReviewed = sourceReview != nil && sourceReview.State == reviewPairConsistent
		}
		carryDone, carryIntentOpen, v1AbortCurrent, baseAdvanced, protocolHistory, integrationAt := baseSyncRESTState(pr.Comments, owner, pr.Head.SHA, pr.HeadParents)
		// Reopening a parked review requires a completed proof of this HEAD.
		// A historical override must not unpark an author's later push merely
		// because that new HEAD has no completion to consume the old marker.
		overrideOpen := currentCompletions > 0 && latestOverride > latestCompletion
		item.IntegrationAt = integrationAt
		item.BaseSyncCandidate = baseSyncCandidateOf(pr, owner)
		if baseAdvanced {
			result.add("yellow", "base_sync_base_advanced", pr.Number,
				"base сдвинулся между intent и done; GraphQL gate должен проверить actual parent и ancestry")
		}
		if v1AbortCurrent && !carryIntentOpen && !carryDone && currentCompletions == 0 {
			result.add("yellow", "base_sync_v1_abort_waiting_review", pr.Number,
				"v1 intent закрыт abort-marker; текущий HEAD ожидает полное содержательное REVIEW")
		} else if v1AbortCurrent && !carryIntentOpen && !carryDone && currentCompletions > 0 && labels["ship"] {
			result.add("yellow", "base_sync_v1_abort_reauthorized", pr.Number,
				"v1 intent закрыт abort-marker; текущий HEAD прошёл полное REVIEW и ждёт обычный MERGE-гейт")
		}

		if labels["changes-requested"] && labels["needs-decision"] {
			result.add("yellow", "route_transition_open", pr.Number,
				"одновременно стоят changes-requested и needs-decision; допустимо только во время handoff")
		}
		if labels["ship"] && labels["changes-requested"] {
			result.add("red", "ship_with_blocking_route", pr.Number,
				"ship конфликтует с changes-requested; интеграционный REVIEW должен был снять разрешение")
		}
		if duplicateCompletionEpoch(pr.Comments, owner, pr.Head.SHA) {
			result.add("red", "same_head_reviewed_twice", pr.Number,
				"у текущего HEAD два разных committed-review без разделяющего pp:review-again")
		}
		if currentCompletions == 0 && currentClaimCount(pr.Comments, owner, pr.Head.SHA) > 0 {
			result.add("yellow", "unfinished_review_transaction", pr.Number,
				"на текущем HEAD есть claim без committed completion; нужен recovery")
		}

		if pr.Draft || labels["hold"] {
			continue
		}
		if labels["ship"] {
			switch {
			case labels["needs-decision"] && !overrideOpen:
				result.HumanWaiting = append(result.HumanWaiting, item)
			case carryIntentOpen:
				item.Stage = "integration-merge-recovery"
				result.ReviewCandidates = append(result.ReviewCandidates, item)
				result.MergeCandidates = append(result.MergeCandidates, item)
				result.add("yellow", "base_sync_recovery", pr.Number,
					"есть pp:base-sync-intent без done; MERGE должен восстановить транзакцию")
			case overrideOpen && carryDone && headIsBaseSyncMerge(pr):
				// A later trusted human request invalidates the previous review
				// epoch even when ship is still present. Recheck the integration
				// HEAD before MERGE may rely on the sticky ship intent.
				item.Stage = "integration-review"
				result.ReviewCandidates = append(result.ReviewCandidates, item)
			case overrideOpen:
				// For an ordinary HEAD, a new review epoch requires a full
				// content review; neither ship nor reviewed is proof for it.
				result.ContentReviewCandidates = append(result.ContentReviewCandidates, item)
			case carryDone && currentCompletions > 0:
				item.Stage = "integration-merge-ready"
				result.ReviewCandidates = append(result.ReviewCandidates, item)
				result.MergeCandidates = append(result.MergeCandidates, item)
				result.add("yellow", "base_sync_waiting_merge", pr.Number,
					"интеграционное REVIEW готово; барьер остаётся у PR до фактического merge")
			case v1AbortCurrent && currentCompletions > 0:
				// The aborted v1 transaction is audit history only. The current HEAD
				// has a fresh full review and must use the ordinary exact-HEAD path;
				// the mutation gate still proves the new human ship in GraphQL.
				item.Stage = "merge"
				result.MergeCandidates = append(result.MergeCandidates, item)
			case v1AbortCurrent && currentCompletions == 0:
				result.ContentReviewCandidates = append(result.ContentReviewCandidates, item)
			case pr.FullCurrentReview:
				// Explicit full current-HEAD re-review closes its own epoch; older
				// source reviews and a merge-shaped HEAD do not make it a carry.
				// The independent mutation gate still proves current ship and CI.
				item.Stage = "merge"
				result.MergeCandidates = append(result.MergeCandidates, item)
			case currentCompletions > 0 && depth == currentCompletions && !protocolHistory:
				// A PR may be opened with a merge commit already at its first HEAD.
				// With no earlier committed review or base-sync transaction, its
				// first review is a full content review of that exact HEAD, not a
				// carried integration review of the merge's first parent. The
				// independent mutation gate still proves review, ship and CI.
				item.Stage = "merge"
				result.MergeCandidates = append(result.MergeCandidates, item)
			case depth > currentCompletions && headIsBaseSyncMerge(pr) && !legacySourceReviewed:
				// A legacy integration review cannot reconstruct the first parent's
				// content proof. Do not grant this PR single-flight ownership only to
				// have the independent GraphQL gate reject it on every retry.
				item.Stage = "legacy-source-proof-missing"
				result.HumanWaiting = append(result.HumanWaiting, item)
				result.add("yellow", "legacy_source_review_missing", pr.Number,
					"первый родитель merge-коммита не имеет доверенного завершённого REVIEW; требуется восстановление маршрута человеком, остальные PR не блокируются")
			case currentCompletions > 0 && depth > currentCompletions && headIsBaseSyncMerge(pr):
				item.Stage = "legacy-integration-merge-ready"
				result.ReviewCandidates = append(result.ReviewCandidates, item)
				result.MergeCandidates = append(result.MergeCandidates, item)
				result.add("yellow", "legacy_ship_waiting_merge", pr.Number,
					"legacy-интеграционное REVIEW готово; следующий ход принадлежит MERGE")
			case carryDone && currentCompletions == 0:
				item.Stage = "integration-review"
				result.ReviewCandidates = append(result.ReviewCandidates, item)
				result.add("yellow", "base_sync_waiting_review", pr.Number,
					"ship сохранён; текущий HEAD ожидает интеграционное REVIEW")
			case currentCompletions == 0 && depth > 0 && headIsBaseSyncMerge(pr):
				// REST cannot prove legacy timeline edge order, but the merge shape of
				// the head commit is a fact. Expose this as a priority candidate;
				// REVIEW still performs the full GraphQL gate.
				item.Stage = "legacy-integration-review"
				result.ReviewCandidates = append(result.ReviewCandidates, item)
				result.add("yellow", "legacy_ship_waiting_review_validation", pr.Number,
					"повторный ship после старого base-sync: REVIEW должен проверить GraphQL lineage")
			case currentCompletions == 0 && depth == 0 && !protocolHistory:
				// ship is sticky intent for this exact HEAD, not proof that review has
				// already happened. Keep a first-time PR executable in the content lane.
				result.ContentReviewCandidates = append(result.ContentReviewCandidates, item)
				result.add("yellow", "ship_waiting_initial_review", pr.Number,
					"ship сохранён как разрешение слить этот HEAD после успешного REVIEW")
			case currentCompletions == 0 && !protocolHistory:
				// Ordinary next FIX round: earlier HEADs were reviewed, this one is a
				// plain push. It belongs to the content lane, not the integration lane.
				result.ContentReviewCandidates = append(result.ContentReviewCandidates, item)
				result.add("yellow", "ship_waiting_next_round_review", pr.Number,
					"ship сохранён; новый HEAD после доработки ожидает обычное REVIEW")
			case currentCompletions > 0:
				item.Stage = "merge"
				result.MergeCandidates = append(result.MergeCandidates, item)
			default:
				result.HumanWaiting = append(result.HumanWaiting, item)
				result.add("yellow", "ship_without_current_review_proof", pr.Number,
					"ship есть, но доказательств ревью текущего HEAD нет при существующей истории протокола; нужен человек")
			}
			continue
		}
		switch {
		case labels["needs-decision"] && !overrideOpen:
			result.HumanWaiting = append(result.HumanWaiting, item)
		case labels["changes-requested"] && !overrideOpen:
			result.FixCandidates = append(result.FixCandidates, item)
		case depth > currentCompletions && headIsBaseSyncMerge(pr) && !legacySourceReviewed && !carryDone && !v1AbortCurrent && !pr.FullCurrentReview && !overrideOpen:
			// A completed review of this HEAD is not enough to turn an earlier
			// needs-decision review of a different SHA into source proof. Show the
			// recovery before asking for ship; otherwise the owner is invited into
			// a merge gate that cannot succeed.
			item.Stage = "legacy-source-proof-missing"
			result.HumanWaiting = append(result.HumanWaiting, item)
			result.add("yellow", "legacy_source_review_missing", pr.Number,
				"первый родитель merge-коммита не имеет доверенного завершённого REVIEW; ship не поможет: нужен новый обычный content HEAD и полное REVIEW")
		case labels["reviewed"] && currentCompletions > 0 && !overrideOpen:
			// Valid-looking current review is waiting for the human ship decision.
			result.ReviewedWaitingShip = append(result.ReviewedWaitingShip, item)
		case currentCompletions > 0 && !overrideOpen:
			result.add("yellow", "review_without_route", pr.Number,
				"committed-review текущего HEAD есть, но маршрутная метка отсутствует")
			result.HumanWaiting = append(result.HumanWaiting, item)
		default:
			result.ContentReviewCandidates = append(result.ContentReviewCandidates, item)
		}
	}
	sortCandidates(result.ContentReviewCandidates)
	sortCandidates(result.ReviewCandidates)
	applySingleFlight(&result)
	result.ReviewDispatchCandidates = append(result.ReviewDispatchCandidates, result.ReviewCandidates...)
	result.ReviewDispatchCandidates = append(result.ReviewDispatchCandidates, result.ParallelReviewCandidates...)
	setMergeExecutable(&result)
	result.ReviewBacklog = append(result.ReviewBacklog, result.ContentReviewCandidates...)
	if result.IntegrationOwner != nil && candidatePriority(result.IntegrationOwner.Stage) == 1 {
		result.ReviewBacklog = append(result.ReviewBacklog, *result.IntegrationOwner)
	}
	sortCandidates(result.ReviewBacklog)
	sortCandidates(result.ReviewedWaitingShip)
	sortMergeCandidates(result.MergeCandidates)
	sortMergeCandidates(result.MergeExecutable)
	sortCandidates(result.FixCandidates)
	sortCandidates(result.HumanWaiting)
	if routing != nil {
		routing.finishObservations(&result)
	}
	return result
}

func analyzeIssues(result *report, issues []apiIssue, prs []apiPull, owner string) {
	result.IssuesChecked = len(issues)
	now := time.Now().UTC()
	for _, issue := range issues {
		if issue.State != "open" {
			continue
		}
		repaired := map[int64]bool{}
		for _, comment := range issue.Thread {
			if !trustedUnedited(comment, owner) {
				continue
			}
			for _, match := range displayRepair.FindAllStringSubmatch(comment.Body, -1) {
				id, err := strconv.ParseInt(match[1], 10, 64)
				if err == nil && id < comment.ID {
					repaired[id] = true
				}
			}
		}
		for _, comment := range issue.Thread {
			if !trustedUnedited(comment, owner) || repaired[comment.ID] {
				continue
			}
			visible, ok := triageVisibleText(comment.Body)
			if ok && looksLikeUTF8DecodedAsWindows1251(visible) {
				result.addIssue("red", "triage_text_mojibake", issue.Number,
					fmt.Sprintf("TRIAGE comment %d повреждён кодировкой и не имеет pp:display-repair", comment.ID))
			}
		}

		labels := labelSet(issue.Labels)
		if labels["ready-fix"] && labels["needs-decision"] && !labels["approved"] {
			result.addIssue("yellow", "issue_route_conflict", issue.Number,
				"ready-fix конфликтует с needs-decision: автоматический FIX остановлен до явного решения")
		}
		if labels["manual"] && (labels["approved"] || labels["ready-fix"] || labels["plan-needed"] || labels["in-work"]) {
			result.addIssue("yellow", "manual_route_conflict", issue.Number,
				"manual сочетается с автоматической маршрутной меткой, которая не будет исполнена")
		}
		route := inspectTriageRoute(issue, owner)
		routeFinding := false
		routeMismatch := false
		if route.hasClaim && !route.ready {
			result.addIssue("yellow", "fix_issue_not_executable", issue.Number, route.reason)
			routeFinding = true
		}
		if route.hasClaim && route.ready {
			switch {
			case route.route == "ready-fix" && labels["needs-decision"] && !labels["approved"]:
				routeMismatch = true
				result.addIssue("yellow", "triage_route_label_mismatch", issue.Number,
					"TRIAGE route=ready-fix, но issue помечена needs-decision без последующего approved")
			case route.route == "needs-decision" && labels["ready-fix"] && !labels["approved"]:
				routeMismatch = true
				result.addIssue("yellow", "triage_route_label_mismatch", issue.Number,
					"TRIAGE route=needs-decision, но issue помечена ready-fix без следов решения человека")
			}
		}
		priority, prioritySource := queuePriority(labels, issue.CreatedAt, now)
		item := candidate{
			Number: issue.Number, Title: issue.Title, URL: issue.HTMLURL,
			Stage: "fix-issue", Priority: priority, PrioritySource: prioritySource,
			UpdatedAt: issue.UpdatedAt,
		}
		if labels["hold"] || labels["manual"] {
			continue
		}
		if routeMismatch {
			item.Stage = "human-decision"
			result.HumanWaiting = append(result.HumanWaiting, item)
			continue
		}
		switch {
		case labels["plan-needed"] && labels["approved"]:
			item.Stage = "plan"
			result.PlanCandidates = append(result.PlanCandidates, item)
		case labels["plan-needed"]:
			item.Stage = "plan-needs-approval"
			result.HumanWaiting = append(result.HumanWaiting, item)
		case labels["plan-in-review"]:
			// The plan PR is visible in REVIEW; product FIX must wait for its merge.
		case labels["approved"] || labels["ready-fix"] && !labels["needs-decision"]:
			if labels["in-work"] {
				continue
			}
			if references := openPullsReferencingIssue(issue.Number, prs); len(references) > 0 {
				items := make([]string, 0, len(references))
				for _, number := range references {
					items = append(items, fmt.Sprintf("#%d", number))
				}
				result.addIssue("yellow", "fix_issue_referenced_by_open_pull", issue.Number,
					"заявка исключена из FIX-очереди: её номер упомянут в открытых PR "+strings.Join(items, ", "))
				continue
			}
			if !route.ready {
				if !routeFinding {
					result.addIssue("yellow", "fix_issue_not_executable", issue.Number, route.reason)
				}
				continue
			}
			if issue.CommentCount > len(issue.Thread) {
				result.addIssue("yellow", "fix_issue_incomplete_comments", issue.Number,
					"заявка исключена из FIX-очереди: снимок комментариев неполон")
				continue
			}
			item.EligibilityDigest = fixIssueEligibilityDigest(issue)
			result.FixCandidates = append(result.FixCandidates, item)
		case labels["needs-decision"]:
			item.Stage = "human-decision"
			result.HumanWaiting = append(result.HumanWaiting, item)
		}
	}
	sortCandidates(result.PlanCandidates)
	sortCandidates(result.FixCandidates)
	sortCandidates(result.HumanWaiting)
}

// fixIssueEligibilityDigest is an election revision, not authorization to
// change GitHub. A future FIX gate must re-read eligibility and the canonical
// project protocol immediately before each mutation. The 160-bit prefix fits
// the scheduler's existing exact-target reservation key (historically HEAD).
func fixIssueEligibilityDigest(issue apiIssue) string {
	labels := make([]string, 0, len(issue.Labels))
	for _, label := range issue.Labels {
		labels = append(labels, label.Name)
	}
	sort.Strings(labels)
	comments := append([]apiComment(nil), issue.Thread...)
	sort.Slice(comments, func(i, j int) bool { return comments[i].ID < comments[j].ID })
	input := struct {
		Version   int          `json:"version"`
		Number    int          `json:"number"`
		State     string       `json:"state"`
		Title     string       `json:"title"`
		Body      string       `json:"body"`
		UpdatedAt string       `json:"updated_at"`
		Labels    []string     `json:"labels"`
		Comments  []apiComment `json:"comments"`
	}{1, issue.Number, issue.State, issue.Title, issue.Body, issue.UpdatedAt, labels, comments}
	encoded, _ := json.Marshal(input) // fixed Go types cannot fail to marshal
	sum := sha256.Sum256(encoded)
	return fmt.Sprintf("%x", sum[:20])
}

func openPullsReferencingIssue(number int, prs []apiPull) []int {
	pattern := regexp.MustCompile(fmt.Sprintf(`(^|[^0-9])#%d([^0-9]|$)`, number))
	references := []int{}
	for _, pr := range prs {
		if pr.State == "open" && pattern.MatchString(pr.Title+"\n"+pr.Body) {
			references = append(references, pr.Number)
		}
	}
	sort.Ints(references)
	return references
}

type triageRouteState struct {
	hasClaim bool
	ready    bool
	route    string
	reason   string
}

func inspectTriageRoute(issue apiIssue, owner string) triageRouteState {
	thread := append([]apiComment(nil), issue.Thread...)
	sort.SliceStable(thread, func(i, j int) bool {
		if thread[i].CreatedAt == thread[j].CreatedAt {
			return thread[i].ID < thread[j].ID
		}
		return thread[i].CreatedAt < thread[j].CreatedAt
	})
	var root *apiComment
	for index := range thread {
		comment := &thread[index]
		if !trustedUnedited(*comment, owner) || !hasExactLine(comment.Body, "<!-- pp:triage -->") {
			continue
		}
		if root == nil || comment.CreatedAt < root.CreatedAt ||
			(comment.CreatedAt == root.CreatedAt && comment.ID < root.ID) {
			root = comment
		}
	}
	if root == nil {
		return triageRouteState{reason: "eligible FIX issue has no canonical trusted triage"}
	}
	if !strings.Contains(root.Body, "pp:triage-route-claim") {
		return triageRouteState{ready: true}
	}
	state := triageRouteState{hasClaim: true}
	normalized := strings.ReplaceAll(root.Body, "\r\n", "\n")
	claims := triageRouteClaim.FindAllStringSubmatch(root.Body, -1)
	if len(claims) != 1 {
		state.reason = "canonical triage has a malformed route claim"
		return state
	}
	fingerprint := claims[0][1]
	records := triageRouteRecord.FindAllStringSubmatch(normalized, -1)
	if len(records) != 1 || fmt.Sprintf("%x", sha256.Sum256([]byte(records[0][1]))) != fingerprint {
		state.reason = "canonical triage route record is malformed or its fingerprint does not match"
		return state
	}
	recordIssue, err := strconv.Atoi(records[0][2])
	if err != nil || recordIssue != issue.Number {
		state.reason = "canonical triage route record names another issue"
		return state
	}
	state.route = records[0][3]
	claimID := strconv.FormatInt(root.ID, 10)
	labelsCommitted, replyCommitted, done, voided := false, false, false, false
	replyRequired := records[0][4] == "required"
	for _, comment := range thread {
		if !trustedUnedited(comment, owner) || comment.CreatedAt < root.CreatedAt ||
			(comment.CreatedAt == root.CreatedAt && comment.ID <= root.ID) {
			continue
		}
		for _, match := range triageRouteLabels.FindAllStringSubmatch(comment.Body, -1) {
			if match[1] == claimID && match[2] == fingerprint {
				labelsCommitted = true
			}
		}
		for _, match := range triageAuthorReply.FindAllStringSubmatch(comment.Body, -1) {
			if match[1] == claimID && match[2] == fingerprint {
				replyCommitted = true
			}
		}
		for _, match := range triageRouteDone.FindAllStringSubmatch(comment.Body, -1) {
			if match[1] == claimID && match[2] == fingerprint && labelsCommitted && (!replyRequired || replyCommitted) {
				done = true
			}
		}
		for _, match := range triageRouteVoid.FindAllStringSubmatch(comment.Body, -1) {
			if match[1] == claimID {
				voided = true
			}
		}
	}
	// Право объявить транзакцию мёртвой — у человека, и только точной строкой:
	// TRIAGE не может ни завершить чужой label POST, ни доказать его владельца.
	// После void маршрутной записи больше нет — FIX идёт по фактическим меткам.
	if voided {
		return triageRouteState{ready: true}
	}
	if !done {
		state.reason = "TRIAGE route claim is unfinished; FIX must wait for matching labels/reply/done markers"
		return state
	}
	state.ready = true
	return state
}

func hasExactLine(body, line string) bool {
	for _, value := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if value == line {
			return true
		}
	}
	return false
}

func triageVisibleText(body string) (string, bool) {
	const marker = "<!-- pp:triage -->"
	for offset := 0; offset <= len(body); {
		next := strings.Index(body[offset:], marker)
		if next < 0 {
			return "", false
		}
		index := offset + next
		lineStart := index == 0 || body[index-1] == '\n'
		lineEnd := index+len(marker) == len(body) || body[index+len(marker)] == '\n'
		if lineStart && lineEnd {
			return strings.TrimSuffix(body[:index], "\n"), true
		}
		offset = index + len(marker)
	}
	return "", false
}

func looksLikeUTF8DecodedAsWindows1251(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		encoded, err := charmap.Windows1251.NewEncoder().Bytes([]byte(line))
		if err != nil || !utf8.Valid(encoded) || string(encoded) == line {
			continue
		}
		// Reversible conversion alone can match a short, unusual but legitimate
		// string. These artifacts are characteristic of UTF-8 Russian decoded as
		// Windows-1251 and keep the health check conservative.
		if strings.Contains(line, "вЂ") || strings.Contains(line, "В«") ||
			strings.Contains(line, "В»") || strings.Count(line, "Р")+strings.Count(line, "С") >= 3 {
			return true
		}
	}
	return false
}

func checkContract(result *report, path string) {
	data, err := readContract(path)
	if err != nil {
		result.add("red", "contract_unreadable", 0, fmt.Sprintf("не удалось прочитать активный REVIEW contract: %v", err))
		return
	}
	text := string(data)
	for _, required := range []string{
		"(priority ASC, review-depth ASC, number ASC)",
		"Не сортируй очередь только по номеру PR",
		"single_flight_barrier` защищает только интеграционную полосу",
		"Интеграционное REVIEW не повторяет содержательный аудит",
	} {
		if !strings.Contains(text, required) {
			result.add("red", "unfair_review_contract", 0,
				"активный REVIEW contract не гарантирует breadth-first порядок")
			return
		}
	}
	for _, required := range []string{
		"Полный health-election выполняется один раз в `next review`",
		"обычная цель обязана входить в `content_review_candidates`",
		"review_completion_gate=target-v1",
		"номер/HEAD цели, open/base/draft,",
		"routing labels, review-depth и стабильную server timeline/epoch",
		"HMAC",
		"expires_at",
		"Для integration-stage и любого fallback-протокола повторная глобальная",
		"проверка перед мутацией остаётся обязательной",
	} {
		if !strings.Contains(text, required) {
			result.add("red", "unsafe_target_review_contract", 0,
				"активный REVIEW contract не связывает быстрый target-gate с выданной целью")
			return
		}
	}
	skillsRoot := filepath.Dir(filepath.Dir(path))
	mergeData, err := readContract(filepath.Join(skillsRoot, "merge-shepherd", "SKILL.md"))
	if err != nil || !strings.Contains(text, "pp:base-sync-done") ||
		!strings.Contains(text, "single-flight-барьер") ||
		!strings.Contains(text, "Позиция edge нового коммита относительно") ||
		!strings.Contains(text, "доказывай графом") ||
		strings.Contains(text, "обязан быть ровно одним `PullRequestCommit` после") ||
		!strings.Contains(string(mergeData), "pp:base-sync-intent") ||
		!strings.Contains(string(mergeData), "повторный человеческий `ship` при валидной") ||
		!strings.Contains(string(mergeData), "single-flight-барьер") {
		result.add("red", "unsafe_base_sync_contract", 0,
			"активные REVIEW/MERGE contracts не гарантируют перенос ship и single-flight через доказанный base-sync")
		return
	}
	// Гарантии merge-cleanup отвечают за отдельный шаг — их поломка не должна
	// маскироваться под проблему переноса ship/base-sync (#1524).
	if !strings.Contains(string(mergeData), "pp:merge-cleanup-intent") ||
		!strings.Contains(string(mergeData), "complete merge-cleanup") {
		result.add("red", "unsafe_merge_cleanup_contract", 0,
			"в merge-shepherd contract нет гарантий merge-cleanup (pp:merge-cleanup-intent / complete merge-cleanup)")
		return
	}
	// A current full content review has its own sticky authorization lane. An
	// older merge-shaped HEAD must not force its consumer back into legacy carry.
	for _, required := range []string{
		"Полное содержательное REVIEW текущего HEAD не является legacy reauthorization",
		"исторический ship первого родителя не требуется",
		"Это правило не применяется к одному лишь интеграционному REVIEW",
	} {
		if !strings.Contains(string(mergeData), required) {
			result.add("red", "unsafe_current_ship_contract", 0,
				"активный MERGE contract не различает полное REVIEW текущего HEAD и legacy reauthorization")
			return
		}
	}
	for _, name := range []string{"triage-issues", "plan-approved", "fix-approved", "review-queue", "merge-shepherd", "tail-issues"} {
		data, err := readContract(filepath.Join(skillsRoot, name, "SKILL.md"))
		if err != nil {
			result.add("red", "utf8_contract_unreadable", 0,
				fmt.Sprintf("не удалось прочитать %s contract: %v", name, err))
			return
		}
		for _, required := range []string{"$OutputEncoding = $utf8", "-Encoding UTF8 -Raw", "`@base64`", "байт-в-байт"} {
			if !strings.Contains(string(data), required) {
				result.add("red", "unsafe_utf8_contract", 0,
					fmt.Sprintf("активный %s contract не гарантирует UTF-8 до GitHub-мутаций", name))
				return
			}
		}
	}
}

func readContract(path string) ([]byte, error) {
	entry, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	legacyPath := filepath.Join(filepath.Dir(path), "references", "legacy-protocol.md")
	legacy, legacyErr := os.ReadFile(legacyPath)
	if legacyErr == nil {
		return append(append(entry, '\n'), legacy...), nil
	}
	if !os.IsNotExist(legacyErr) {
		return nil, legacyErr
	}
	return entry, nil
}

func (result *report) finish() {
	red, yellow := 0, 0
	for _, item := range result.Findings {
		switch item.Severity {
		case "red":
			red++
		case "yellow":
			yellow++
		}
	}
	if red > 0 {
		result.State = "red"
	} else if yellow > 0 || len(result.HumanWaiting) > 0 {
		result.State = "yellow"
	}
	next := "нет"
	if len(result.ReviewCandidates) > 0 {
		limit := 2
		if len(result.ReviewCandidates) < limit {
			limit = len(result.ReviewCandidates)
		}
		parts := make([]string, 0, limit)
		for _, item := range result.ReviewCandidates[:limit] {
			parts = append(parts, fmt.Sprintf("#%d(d=%d)", item.Number, item.Depth))
		}
		next = strings.Join(parts, ", ")
	}
	owner := "нет"
	if result.IntegrationOwner != nil {
		owner = fmt.Sprintf("#%d(%s)", result.IntegrationOwner.Number, result.IntegrationOwner.Stage)
	}
	result.Summary = fmt.Sprintf(
		"PR: %d; issues: %d; REVIEW исполняемо: %d (следующие %s); всего ждут REVIEW: %d; содержательное: %d; интеграционный владелец: %s; ждут ship: %d; MERGE исполняемо: %d; всего MERGE: %d; PLAN: %d; FIX: %d; человек: %d; сигналов: %d",
		result.Checked, result.IssuesChecked, len(result.ReviewCandidates), next,
		len(result.ReviewBacklog), len(result.ContentReviewCandidates), owner, len(result.ReviewedWaitingShip), len(result.MergeExecutable), len(result.MergeCandidates), len(result.PlanCandidates), len(result.FixCandidates),
		len(result.HumanWaiting), len(result.Findings))
}

func (result *report) add(severity, code string, pr int, message string) {
	result.Findings = append(result.Findings, finding{Severity: severity, Code: code, PR: pr, Message: message})
}

func (result *report) addIssue(severity, code string, issue int, message string) {
	result.Findings = append(result.Findings, finding{Severity: severity, Code: code, Issue: issue, Message: message})
}

// needsHeadParents limits the extra commit read to pull requests whose stage
// can depend on it: ship candidates, v1-abort diagnostics, and reviewed heads
// with older review proof.
// The latter need their parents before we can safely ask the owner for ship.
func needsHeadParents(pr apiPull, owner string) bool {
	if pr.State != "open" || pr.Base.Ref != "main" || pr.Draft || pr.Head.SHA == "" {
		return false
	}
	labels := labelSet(pr.Labels)
	if labels["manual"] {
		return false
	}
	if labels["ship"] || abortMarkerWantsHeadParents(pr, owner) {
		return true
	}
	if !labels["reviewed"] || labels["hold"] || labels["needs-decision"] || labels["changes-requested"] {
		return false
	}
	current, _, _ := currentProtocolState(pr.Comments, owner, pr.Head.SHA)
	return reviewDepth(pr.Comments, owner) > current
}

// abortMarkerWantsHeadParents расширяет чтение родителей на PR, у которого
// есть доверенный неотредактированный abort-маркер ровно для текущего HEAD.
// В штатном состоянии после v1-abort метка ship уже снята, поэтому лимит
// needsHeadParents оставлял диагностику base_sync_v1_abort_waiting_review
// без данных — parents не загружались и abort не распознавался (#1605).
// Сам маркер ничего не разрешает: форма двух родителей, связь с intent и
// доверенный автор по-прежнему проверяются там, где abort распознаётся.
func abortMarkerWantsHeadParents(pr apiPull, owner string) bool {
	if pr.State != "open" || pr.Base.Ref != "main" || pr.Draft || pr.Head.SHA == "" {
		return false
	}
	for _, comment := range pr.Comments {
		if !trustedUnedited(comment, owner) {
			continue
		}
		for _, match := range baseSyncV1Abort.FindAllStringSubmatch(comment.Body, -1) {
			if match[2] == pr.Head.SHA {
				return true
			}
		}
	}
	return false
}

// headIsBaseSyncMerge reports whether the head commit has the shape every
// base-sync leaves behind: a merge of the reviewed head with the base branch.
// Review history alone never proves this, and an ordinary FIX round —
// changes-requested, push, green review — produces exactly the same comment
// trail as a legacy base-sync. Unknown parents count as "not a merge": a false
// integration owner hides the real one from REVIEW and deadlocks the lane,
// while a missed one only falls back to the full GraphQL gate in MERGE.
func headIsBaseSyncMerge(pr apiPull) bool {
	return len(pr.HeadParents) == 2
}

// baseSyncCandidateOf собирает кандидата для двухродительского HEAD. Первый
// родитель — ветка до освежения, второй — влитая основная: такой порядок
// оставляет и update-branch, и обычное слияние основной в ветку.
//
// Функция ничего не доказывает и не выдаёт разрешений: она сообщает форму
// коммита и то, что видно про ревью исходной версии в комментариях.
func baseSyncCandidateOf(pr apiPull, owner string) *baseSyncCandidate {
	if !headIsBaseSyncMerge(pr) {
		return nil
	}
	// Ревью ТЕКУЩЕГО HEAD проверяется тем же строгим контрактом, что и ревью
	// исходной версии: одиночный completion, сиротский claim или несовпавший
	// epoch committed-пары не образуют. Иначе поле обещало бы потребителю
	// пару, которой нет, — а он машинный и спорить с именем не станет.
	current := reviewPairFor(pr.Comments, owner, pr.Head.SHA)
	return &baseSyncCandidate{
		From:                pr.HeadParents[0],
		Base:                pr.HeadParents[1],
		To:                  pr.Head.SHA,
		Source:              "head_parents",
		CurrentHeadReviewed: current != nil && current.State == reviewPairConsistent,
		FromReview:          reviewPairFor(pr.Comments, owner, pr.HeadParents[0]),
		ConsumerMustVerify: []string{
			"base_ancestry",
			"merge_tree",
			"required_checks",
			"timeline_epoch",
		},
	}
}

// reviewPairFor проверяет связность committed-пары ревью указанной версии
// ветки в пределах того, что видно снимку: completion, его claim и названное
// заключение обязаны ссылаться друг на друга, совпадать по SHA и epoch и быть
// доверенными неотредактированными комментариями.
//
// Несогласованная пара отдаётся идентификаторами БЕЗ вердикта: «нашёл
// completion» и «ревью доказано» — разные утверждения, и снимок обязан
// различать их явно.
func reviewPairFor(comments []apiComment, owner, sha string) *reviewPairEvidence {
	return matchReviewPair(comments, owner, sha, true)
}

// Очередь legacy base-sync сохраняет прежние критерии. Только диагностика
// base_sync_candidate дополнительно требует отдельную строку маркера ревью.
func matchReviewPair(comments []apiComment, owner, sha string, requireMarker bool) *reviewPairEvidence {
	var completion *reviewPairEvidence
	for _, comment := range comments {
		if !trustedUnedited(comment, owner) {
			continue
		}
		for _, match := range completionLine.FindAllStringSubmatch(comment.Body, -1) {
			if !strings.EqualFold(match[1], sha) {
				continue
			}
			reviewID, err := strconv.ParseInt(match[2], 10, 64)
			if err != nil {
				continue
			}
			claimID, err := strconv.ParseInt(match[3], 10, 64)
			if err != nil {
				continue
			}
			completion = &reviewPairEvidence{
				SHA: sha, ReviewComment: reviewID, Claim: claimID, Epoch: match[4],
			}
		}
	}
	if completion == nil {
		return &reviewPairEvidence{State: reviewPairMissing, SHA: sha}
	}

	claim := claimEvidence(comments, owner, completion.Claim)
	switch {
	case claim == nil:
		completion.State = reviewPairClaimMissing
		return completion
	case !strings.EqualFold(claim.head, sha) || claim.reviewComment != completion.ReviewComment:
		completion.State = reviewPairClaimMissing
		return completion
	case !strings.EqualFold(claim.epoch, completion.Epoch):
		completion.State = reviewPairClaimEpochMismatch
		return completion
	}

	conclusion, found := reviewConclusionBody(comments, completion.ReviewComment)
	switch {
	case !found:
		completion.State = reviewPairReviewMissing
		return completion
	case !trustedUnedited(conclusion, owner):
		completion.State = reviewPairReviewUntrusted
		return completion
	}
	if requireMarker && !reviewMarkerLine.MatchString(conclusion.Body) {
		completion.State = reviewPairReviewMissing
		return completion
	}
	head := reviewedSHALine.FindStringSubmatch(conclusion.Body)
	if head == nil || !strings.EqualFold(head[1], sha) {
		completion.State = reviewPairSHAMismatch
		return completion
	}
	outcome := reviewOutcomeLine.FindStringSubmatch(conclusion.Body)
	if outcome == nil || outcome[1] != "reviewed" {
		completion.State = reviewPairOutcomeNotReviewed
		return completion
	}
	completion.State = reviewPairConsistent
	completion.Outcome = outcome[1]
	return completion
}

type claimShape struct {
	head          string
	reviewComment int64
	epoch         string
}

// claimEvidence находит заявку публикации по её идентификатору комментария.
func claimEvidence(comments []apiComment, owner string, id int64) *claimShape {
	for _, comment := range comments {
		if comment.ID != id || !trustedUnedited(comment, owner) {
			continue
		}
		match := claimLine.FindStringSubmatch(comment.Body)
		if match == nil {
			return nil
		}
		reviewID, err := strconv.ParseInt(match[2], 10, 64)
		if err != nil {
			return nil
		}
		return &claimShape{head: match[1], reviewComment: reviewID, epoch: match[3]}
	}
	return nil
}

func reviewConclusionBody(comments []apiComment, id int64) (apiComment, bool) {
	for _, comment := range comments {
		if comment.ID == id {
			return comment, true
		}
	}
	return apiComment{}, false
}

func labelSet(labels []apiLabel) map[string]bool {
	set := make(map[string]bool, len(labels))
	for _, item := range labels {
		set[item.Name] = true
	}
	return set
}

func trustedUnedited(comment apiComment, owner string) bool {
	return comment.User.Login == owner && comment.CreatedAt != "" && comment.UpdatedAt == comment.CreatedAt
}

// hasReviewAgain shares the established Markdown-aware marker semantics with
// the typed reader, including historical epochs and incomplete publications.
func hasReviewAgain(body string) bool {
	return reviewrouting.HasReviewAgain(body)
}

func reviewDepth(comments []apiComment, owner string) int {
	ids := map[string]bool{}
	for _, comment := range comments {
		if !trustedUnedited(comment, owner) {
			continue
		}
		for _, match := range completionLine.FindAllStringSubmatch(comment.Body, -1) {
			ids[match[2]] = true
		}
	}
	return len(ids)
}

func currentProtocolState(comments []apiComment, owner, head string) (count int, latestCompletion, latestOverride int64) {
	ids := map[string]bool{}
	for _, comment := range comments {
		if !trustedUnedited(comment, owner) {
			continue
		}
		if hasReviewAgain(comment.Body) {
			latestOverride = comment.ID
		}
		for _, match := range completionLine.FindAllStringSubmatch(comment.Body, -1) {
			if match[1] != head {
				continue
			}
			ids[match[2]] = true
			if comment.ID > latestCompletion {
				latestCompletion = comment.ID
			}
		}
	}
	return len(ids), latestCompletion, latestOverride
}

func currentClaimCount(comments []apiComment, owner, head string) int {
	count := 0
	for _, comment := range comments {
		if !trustedUnedited(comment, owner) {
			continue
		}
		for _, match := range claimLine.FindAllStringSubmatch(comment.Body, -1) {
			if match[1] == head {
				count++
			}
		}
	}
	return count
}

type baseSyncIntentShape struct {
	from, base, previous, shipEvent, createdAt string
}

type baseSyncDoneShape struct {
	intentID                      int64
	from, to, previous, shipEvent string
}

// baseSyncRESTState is deliberately only an operational hint. The mutation
// contracts still prove comment nodes, timeline edges and commit parents with
// two stable GraphQL snapshots before changing GitHub state.
func baseSyncRESTState(comments []apiComment, owner, head string, headParents []string) (doneCurrent, intentOpen, v1AbortCurrent, baseAdvanced, protocolHistory bool, integrationAt string) {
	intents := map[int64]baseSyncIntentShape{}
	doneIntents := map[int64]bool{}
	dones := map[int64]baseSyncDoneShape{}
	abortCounts := map[int64]int{}
	for _, comment := range comments {
		if !trustedUnedited(comment, owner) {
			continue
		}
		if match := baseSyncIntent.FindStringSubmatch(comment.Body); match != nil {
			protocolHistory = true
			intents[comment.ID] = baseSyncIntentShape{from: match[1], base: match[2], previous: match[7], shipEvent: match[6], createdAt: comment.CreatedAt}
		}
		if match := baseSyncDone.FindStringSubmatch(comment.Body); match != nil {
			protocolHistory = true
			intentID, err := strconv.ParseInt(match[1], 10, 64)
			intent, ok := intents[intentID]
			if err != nil || !ok || intentID >= comment.ID || intent.from != match[2] ||
				intent.previous != match[5] || intent.shipEvent != match[6] {
				continue
			}
			doneIntents[intentID] = true
			dones[comment.ID] = baseSyncDoneShape{
				intentID: intentID, from: match[2], to: match[3],
				previous: match[5], shipEvent: match[6],
			}
			if match[3] == head {
				doneCurrent = true
				baseAdvanced = intent.base != match[4]
				startedAt := baseSyncIntegrationStart(intent, intents, dones)
				if integrationAt == "" || startedAt < integrationAt {
					integrationAt = startedAt
				}
			}
		}
	}
	// Parse aborts only after the complete intent/done pass. REST comment slices
	// are normally ordered, but an operational safety decision must not depend on
	// the caller preserving that order.
	for _, comment := range comments {
		if !trustedUnedited(comment, owner) {
			continue
		}
		for _, match := range baseSyncV1Abort.FindAllStringSubmatch(comment.Body, -1) {
			protocolHistory = true
			intentID, err := strconv.ParseInt(match[1], 10, 64)
			intent, ok := intents[intentID]
			if err != nil || !ok || doneIntents[intentID] || intentID >= comment.ID || match[2] != head ||
				len(headParents) != 2 || headParents[0] != intent.from || headParents[1] != intent.base {
				continue
			}
			abortCounts[intentID]++
		}
	}
	abortedIntents := map[int64]bool{}
	for intentID, count := range abortCounts {
		if count == 1 {
			abortedIntents[intentID] = true
			v1AbortCurrent = true
		}
	}
	// A canonical done for the current HEAD remains authoritative. An abort is
	// only the fail-closed tombstone for an otherwise unmatched v1 intent.
	v1AbortCurrent = v1AbortCurrent && !doneCurrent
	for id, intent := range intents {
		if doneIntents[id] || abortedIntents[id] || !intentCanDescribeCurrentHead(intent, head, headParents) {
			continue
		}
		// A valid done for the current merge commit completes this exact
		// parent-to-head transition. Any other unmatched intent from the same
		// first parent is a parallel/stale duplicate, not a new recovery owner.
		if doneCurrent && len(headParents) == 2 && headParents[0] == intent.from {
			continue
		}
		intentOpen = true
		startedAt := baseSyncIntegrationStart(intent, intents, dones)
		if integrationAt == "" || startedAt < integrationAt {
			integrationAt = startedAt
		}
	}
	return doneCurrent, intentOpen, v1AbortCurrent, baseAdvanced, protocolHistory, integrationAt
}

// baseSyncIntegrationStart preserves ownership across a multi-hop carry chain.
// An updated PR may need another base-sync while it waits for merge. Its new
// intent points at the previous done comment; using only the new comment time
// would let a later PR overtake an already active single-flight owner.
func baseSyncIntegrationStart(intent baseSyncIntentShape, intents map[int64]baseSyncIntentShape, dones map[int64]baseSyncDoneShape) string {
	startedAt := intent.createdAt
	seen := map[int64]bool{}
	current := intent
	for current.previous != "none" {
		doneID, err := strconv.ParseInt(current.previous, 10, 64)
		if err != nil || seen[doneID] {
			break
		}
		seen[doneID] = true
		done, ok := dones[doneID]
		previous, previousOK := intents[done.intentID]
		if !ok || !previousOK || done.to != current.from ||
			done.from != previous.from || done.previous != previous.previous ||
			done.shipEvent != current.shipEvent || previous.shipEvent != current.shipEvent {
			break
		}
		if previous.createdAt < startedAt {
			startedAt = previous.createdAt
		}
		current = previous
	}
	return startedAt
}

// intentCanDescribeCurrentHead limits recovery to a transaction that can still
// be completed without rewriting history: update-branch has either not moved
// the head yet, or it produced the current two-parent merge from intent.from.
// Intents from older heads remain audit history but must not own single-flight.
func intentCanDescribeCurrentHead(intent baseSyncIntentShape, head string, headParents []string) bool {
	return intent.from == head || (len(headParents) == 2 && headParents[0] == intent.from)
}

func duplicateCompletionEpoch(comments []apiComment, owner, head string) bool {
	ids := map[int64]bool{}
	for _, comment := range comments {
		if !trustedUnedited(comment, owner) {
			continue
		}
		if hasReviewAgain(comment.Body) {
			ids = map[int64]bool{}
		}
		for _, match := range completionLine.FindAllStringSubmatch(comment.Body, -1) {
			if match[1] != head {
				continue
			}
			id, err := strconv.ParseInt(match[2], 10, 64)
			if err != nil {
				continue
			}
			ids[id] = true
			if len(ids) > 1 {
				return true
			}
		}
	}
	return false
}

func sortCandidates(items []candidate) {
	sort.Slice(items, func(i, j int) bool {
		if candidatePriority(items[i].Stage) != candidatePriority(items[j].Stage) {
			return candidatePriority(items[i].Stage) < candidatePriority(items[j].Stage)
		}
		if candidatePriority(items[i].Stage) <= 1 {
			return items[i].Number < items[j].Number
		}
		if items[i].Priority != items[j].Priority {
			return items[i].Priority < items[j].Priority
		}
		if items[i].Depth == items[j].Depth {
			return items[i].Number < items[j].Number
		}
		return items[i].Depth < items[j].Depth
	})
}

func sortMergeCandidates(items []candidate) {
	sort.Slice(items, func(i, j int) bool {
		if candidatePriority(items[i].Stage) != candidatePriority(items[j].Stage) {
			return candidatePriority(items[i].Stage) < candidatePriority(items[j].Stage)
		}
		if candidatePriority(items[i].Stage) <= 1 {
			return items[i].Number < items[j].Number
		}
		if items[i].Priority != items[j].Priority {
			return items[i].Priority < items[j].Priority
		}
		return items[i].Number < items[j].Number
	})
}

func queuePriority(labels map[string]bool, createdAt string, now time.Time) (int, string) {
	base, source := 2, "auto:default"
	for priority := 0; priority <= 3; priority++ {
		if labels[fmt.Sprintf("queue:p%d", priority)] {
			base, source = priority, fmt.Sprintf("manual:queue:p%d", priority)
			goto aging
		}
	}
	for priority := 0; priority <= 3; priority++ {
		if labels[fmt.Sprintf("queue:auto:p%d", priority)] {
			base, source = priority, fmt.Sprintf("auto:queue:auto:p%d", priority)
			goto aging
		}
	}
	switch {
	case labels["security"] || labels["severity:critical"] || labels["blocker"] || labels["data-loss"]:
		base, source = 0, "auto:critical-label"
	case labels["bug"]:
		base, source = 1, "auto:bug"
	case labels["enhancement"] || labels["documentation"]:
		base, source = 2, "auto:planned-change"
	case labels["question"]:
		base, source = 3, "auto:question"
	}

aging:
	if created, err := time.Parse(time.RFC3339, createdAt); err == nil && now.After(created) {
		boost := int(now.Sub(created) / (7 * 24 * time.Hour))
		maxBoost := base - 1
		if maxBoost < 0 {
			maxBoost = 0
		}
		if boost > maxBoost {
			boost = maxBoost
		}
		if boost > 0 {
			source += fmt.Sprintf("+aging:%d", boost)
			base -= boost
		}
	}
	return base, source
}

func candidatePriority(stage string) int {
	switch stage {
	case "integration-merge-recovery", "integration-merge-ready", "legacy-integration-merge-ready":
		return 0
	case "integration-review", "legacy-integration-review":
		return 1
	default:
		return 2
	}
}

func applySingleFlight(result *report) {
	if len(result.ReviewCandidates) == 0 {
		result.ReviewCandidates = append([]candidate{}, result.ContentReviewCandidates...)
		return
	}
	// Stage priority decides which worker can act, but it must not replace an
	// already visible owner. The earliest base-sync intent owns the lane across
	// review/merge transitions; legacy chains without an intent use PR number.
	owner := result.ReviewCandidates[0]
	for _, item := range result.ReviewCandidates[1:] {
		if integrationOwnerLess(item, owner) {
			owner = item
		}
	}
	result.IntegrationOwner = &owner
	deferredIntegration := len(result.ReviewCandidates) - 1
	if candidatePriority(owner.Stage) == 0 {
		result.ReviewCandidates = append([]candidate{}, result.ContentReviewCandidates...)
		result.add("yellow", "single_flight_barrier", owner.Number,
			fmt.Sprintf("владелец интеграционной полосы ждёт MERGE; содержательное REVIEW остаётся открытым (%d кандидатов), следующих интеграционных отложено: %d", len(result.ContentReviewCandidates), deferredIntegration))
		return
	}
	result.ReviewCandidates = []candidate{owner}
	for _, item := range result.ContentReviewCandidates {
		if item.Stage == "review" && item.Depth < 2 {
			result.ParallelReviewCandidates = append(result.ParallelReviewCandidates, item)
		}
	}
	result.add("yellow", "single_flight_barrier", owner.Number,
		fmt.Sprintf("владелец интеграционной полосы; канонический REVIEW проверяет его дельту, содержательных кандидатов вне этой очереди: %d (доступно для нативного параллельного REVIEW: %d), следующих интеграционных отложено: %d", len(result.ContentReviewCandidates), len(result.ParallelReviewCandidates), deferredIntegration))
}

func integrationOwnerLess(left, right candidate) bool {
	if (left.IntegrationAt != "") != (right.IntegrationAt != "") {
		return left.IntegrationAt != ""
	}
	if left.IntegrationAt != "" && right.IntegrationAt != "" && left.IntegrationAt != right.IntegrationAt {
		return left.IntegrationAt < right.IntegrationAt
	}
	return left.Number < right.Number
}

func setMergeExecutable(result *report) {
	if result.IntegrationOwner == nil {
		result.MergeExecutable = append([]candidate{}, result.MergeCandidates...)
		return
	}
	if candidatePriority(result.IntegrationOwner.Stage) != 0 {
		return
	}
	for _, item := range result.MergeCandidates {
		if item.Number == result.IntegrationOwner.Number {
			result.MergeExecutable = []candidate{item}
			return
		}
	}
}

func printReport(writer io.Writer, result report) {
	_, _ = fmt.Fprintf(writer, "pipeline: %s — %s\n", result.State, result.Summary)
	for _, item := range result.Findings {
		target := ""
		if item.PR != 0 {
			target = fmt.Sprintf(" PR #%d", item.PR)
		} else if item.Issue != 0 {
			target = fmt.Sprintf(" issue #%d", item.Issue)
		}
		_, _ = fmt.Fprintf(writer, "- %s %s:%s %s\n", item.Severity, item.Code, target, item.Message)
	}
}
