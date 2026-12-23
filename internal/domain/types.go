package domain

import (
	"context"
	"errors"
	"time"
)

var ErrBootExited = errors.New("Redroid 容器在启动过程中提前退出")

type DevicePowerState string

const (
	DeviceOff      DevicePowerState = "off"
	DeviceBooting  DevicePowerState = "booting"
	DeviceReady    DevicePowerState = "ready"
	DeviceStopping DevicePowerState = "stopping"
	DeviceFault    DevicePowerState = "fault"
)

type APKProbeState string

const (
	APKUnknown   APKProbeState = "unknown"
	APKInstalled APKProbeState = "installed"
	APKAbsent    APKProbeState = "absent"
)

// APKInstallation retains the last confirmed version when ADB is unavailable.
type APKInstallation struct {
	ProbeState  APKProbeState `json:"probeState"`
	VersionCode int64         `json:"versionCode"`
	Version     string        `json:"version"`
}

type PowerPolicy string

const (
	PowerPolicyScreenIdle10m PowerPolicy = "screen_idle_10m"
	PowerPolicyPanelActive   PowerPolicy = "panel_active"
	PowerPolicyAlwaysOn      PowerPolicy = "always_on"
)

type OperationKind string

const (
	OpNone       OperationKind = "none"
	OpPrelaunch  OperationKind = "prelaunch"
	OpRunning    OperationKind = "running"
	OpCancelling OperationKind = "cancelling"
	OpUpdating   OperationKind = "updating"
	OpRecovering OperationKind = "recovering"
)

type RunOrigin string

const (
	OriginSchedule          RunOrigin = "schedule"
	OriginManual            RunOrigin = "manual"
	OriginOverviewEphemeral RunOrigin = "overview_ephemeral"
	OriginExtra             RunOrigin = "extra"
)

type RunStatus string

const (
	RunQueued    RunStatus = "queued"
	RunRunning   RunStatus = "running"
	RunSucceeded RunStatus = "succeeded"
	RunFailed    RunStatus = "failed"
	RunCancelled RunStatus = "cancelled"
	RunExpired   RunStatus = "expired"
)

type AttemptStatus string

const (
	AttemptPreparing   AttemptStatus = "preparing"
	AttemptRunning     AttemptStatus = "running"
	AttemptCancelling  AttemptStatus = "cancelling"
	AttemptSucceeded   AttemptStatus = "succeeded"
	AttemptFailed      AttemptStatus = "failed"
	AttemptInterrupted AttemptStatus = "interrupted"
	AttemptCancelled   AttemptStatus = "cancelled"
)

type StepStatus string

const (
	StepPending   StepStatus = "pending"
	StepRunning   StepStatus = "running"
	StepSucceeded StepStatus = "succeeded"
	StepFailed    StepStatus = "failed"
	StepStopped   StepStatus = "stopped"
	StepUnknown   StepStatus = "unknown"
)

type StepConfidence string

const (
	ConfidenceHigh     StepConfidence = "high"
	ConfidenceDegraded StepConfidence = "degraded"
)

type TaskMode string

const (
	TaskModeVisual TaskMode = "visual"
	TaskModeSource TaskMode = "source"
)

type PlanKind string

const (
	PlanDaily  PlanKind = "daily"
	PlanWeekly PlanKind = "weekly"
)

type PostAction string

const (
	PostRelease   PostAction = "release"
	PostCloseGame PostAction = "close_game"
	PostKeepAlive PostAction = "keep_alive"
)

type UpdateKind string

const (
	UpdateKindMAA UpdateKind = "maa"
	UpdateKindAPK UpdateKind = "apk"
)

type RepeatMode string

const (
	RepeatLoop       RepeatMode = "loop"
	RepeatOnce       RepeatMode = "once"
	RepeatOnceRemove RepeatMode = "once_remove"
)

type SequenceBlockKind string

const (
	SeqBlockSingle       SequenceBlockKind = "single"
	SeqBlockDaily        SequenceBlockKind = "daily"
	SeqBlockWeekly       SequenceBlockKind = "weekly"
	SeqBlockDateSchedule SequenceBlockKind = "date_schedule"
)

// Capabilities declares what the current target/node supports so UI & control plane stay platform-agnostic.
type Capabilities struct {
	NodeName        string `json:"nodeName"`
	TargetKind      string `json:"targetKind"` // e.g., "redroid", "android_adb", "windows_agent"
	Arch            string `json:"arch"`
	CanPowerControl bool   `json:"canPowerControl"`
	CanStreamScreen bool   `json:"canStreamScreen"`
	CanInstallAPK   bool   `json:"canInstallApk"`
	CanRunMAA       bool   `json:"canRunMaa"`
	DiskFreeBytes   uint64 `json:"diskFreeBytes"`
	DiskTotalBytes  uint64 `json:"diskTotalBytes"`
}

// Declarative Task Step Schema types (loaded from schemas/tasks/*.json).
type OptionSchema struct {
	Value any    `json:"value"`
	Label string `json:"label"`
}

type FieldSchema struct {
	Key         string           `json:"key"`
	Label       string           `json:"label"`
	Type        string           `json:"type"` // boolean | integer | number | slider | string | select | multiselect | tags
	ItemType    string           `json:"itemType,omitempty"`
	ValueType   string           `json:"valueType,omitempty"`
	Default     any              `json:"default"`
	Min         *float64         `json:"min,omitempty"`
	Max         *float64         `json:"max,omitempty"`
	Step        *float64         `json:"step,omitempty"`
	Placeholder string           `json:"placeholder,omitempty"`
	OmitIfZero  bool             `json:"omitIfZero,omitempty"`
	OmitIfEmpty bool             `json:"omitIfEmpty,omitempty"`
	BoolMap     bool             `json:"boolMap,omitempty"`
	VisibleWhen map[string][]any `json:"visibleWhen,omitempty"`
	CatalogRef  string           `json:"catalogRef,omitempty"`
	Options     []OptionSchema   `json:"options,omitempty"`
	Risk        string           `json:"risk"` // low | high
}

type StepDefinition struct {
	ID             string         `json:"id"`
	Version        int            `json:"version"`
	Label          string         `json:"label"`
	Description    string         `json:"description"`
	Executor       string         `json:"executor"` // device | maa | system
	MAAType        string         `json:"maaType"`
	Preset         string         `json:"preset,omitempty"`
	RetrySafety    string         `json:"retrySafety"` // safe | conditional | manual
	DefaultEnabled bool           `json:"defaultEnabled"`
	RiskLevel      string         `json:"riskLevel"`
	FixedParams    map[string]any `json:"fixedParams,omitempty"`
	Fields         []FieldSchema  `json:"fields"`
}

// OOP Task & Plan models.
type StepInstance struct {
	ID                string         `json:"id"`
	DefinitionID      string         `json:"definitionId"`
	DefinitionVersion int            `json:"definitionVersion"`
	Label             string         `json:"label,omitempty"`
	Enabled           bool           `json:"enabled"`
	Params            map[string]any `json:"params"`
}

type VisualTaskPayload struct {
	SchemaVersion int            `json:"schemaVersion"`
	Description   string         `json:"description,omitempty"`
	Steps         []StepInstance `json:"steps"`
	PostAction    PostAction     `json:"postAction"`
}

type SingleTask struct {
	Ephemeral        bool               `json:"ephemeral,omitempty"`
	ID               string             `json:"id"`
	Name             string             `json:"name"`
	Mode             TaskMode           `json:"mode"`
	Revision         int                `json:"revision"`
	DefaultLocalTime string             `json:"defaultLocalTime,omitempty"` // HH:MM, default "00:00"
	Visual           *VisualTaskPayload `json:"visual,omitempty"`
	SourcePath       string             `json:"sourcePath,omitempty"`
	SourceContent    string             `json:"sourceContent,omitempty"`
	Archived         bool               `json:"archived"`
	UpdatedAt        int64              `json:"updatedAt"`
	RefPlanCount     int                `json:"refPlanCount,omitempty"`
}

// PlanEntryOverride captures local per-instance insertions (e.g., SingleTasks inserted into a DailyPlan
// inside a WeeklyPlan, or two SingleTasks combined into a composite block) without mutating source templates.
type InsertedTaskSlot struct {
	ID        string `json:"id"`
	TaskID    string `json:"taskId"`
	LocalTime string `json:"localTime"` // HH:MM
}

type PlanEntryOverride struct {
	ReplaceBase     bool               `json:"replaceBase,omitempty"`
	DailyPlanID     string             `json:"dailyPlanId,omitempty"`
	SourceWeekday   *int               `json:"sourceWeekday,omitempty"`
	InsertedTasks   []InsertedTaskSlot `json:"insertedTasks,omitempty"`
	CompositeTasks  []InsertedTaskSlot `json:"compositeTasks,omitempty"`
	TimeOverrides   map[string]string  `json:"timeOverrides,omitempty"`   // child entryID -> instance-local HH:MM
	RemovedSlotIDs  []string           `json:"removedSlotIds,omitempty"`  // child entryIDs removed on this instance only
	TrimmedWeekdays []int              `json:"trimmedWeekdays,omitempty"` // 1..6 days kept for weekly instance
	DisplayName     string             `json:"displayName,omitempty"`
}

type PlanEntry struct {
	Date         string                       `json:"date,omitempty"`
	EndDate      string                       `json:"endDate,omitempty"`
	Kind         SequenceBlockKind            `json:"kind,omitempty"`
	WeeklyPlanID string                       `json:"weeklyPlanId,omitempty"`
	RemovedDates []string                     `json:"removedDates,omitempty"`
	DayOverrides map[string]PlanEntryOverride `json:"dayOverrides,omitempty"`
	ColorRatio   float64                      `json:"colorRatio,omitempty"`
	ID           string                       `json:"id"`
	PlanID       string                       `json:"planId"`
	Position     int                          `json:"position"`
	TaskID       string                       `json:"taskId,omitempty"`
	DailyPlanID  string                       `json:"dailyPlanId,omitempty"`
	Weekday      *int                         `json:"weekday,omitempty"` // 0=Sun..6=Sat
	LocalTime    string                       `json:"localTime,omitempty"`
	Override     *PlanEntryOverride           `json:"override,omitempty"`
}

// ActiveSequence & SequenceBlock represent the top-left sticky "生效任务序列" and sidebar vertical timeline.
type SequenceBlock struct {
	ID         string             `json:"id"`
	Position   int                `json:"position"`
	Kind       SequenceBlockKind  `json:"kind"`
	RefID      string             `json:"refId"` // SingleTask ID, Plan ID, or DateSchedule ID
	Name       string             `json:"name"`
	RepeatMode RepeatMode         `json:"repeatMode"` // loop | once | once_remove
	StartDate  string             `json:"startDate,omitempty"`
	EndDate    string             `json:"endDate,omitempty"`
	LocalTime  string             `json:"localTime,omitempty"`
	Weekday    *int               `json:"weekday,omitempty"`
	Status     string             `json:"status,omitempty"` // active | pending | completed
	Override   *PlanEntryOverride `json:"override,omitempty"`
	ColorRatio float64            `json:"colorRatio,omitempty"` // 0..1 proportion of inserted single tasks
}

type ActiveSequence struct {
	Revision       int             `json:"revision"`
	Timezone       string          `json:"timezone"`
	RepeatMode     RepeatMode      `json:"repeatMode,omitempty"` // sequence-level lifecycle: loop | once | once_remove
	MaxBlocks      int             `json:"maxBlocks"`
	LastExpandedAt int64           `json:"lastExpandedAt"`
	UpdatedAt      int64           `json:"updatedAt"`
	Blocks         []SequenceBlock `json:"blocks"`
}

type TimelinePoint struct {
	BlockID     string            `json:"blockId"`
	BlockName   string            `json:"blockName"`
	Kind        SequenceBlockKind `json:"kind"`
	RepeatMode  RepeatMode        `json:"repeatMode"`
	TaskID      string            `json:"taskId"`
	TaskName    string            `json:"taskName"`
	Date        string            `json:"date"`      // YYYY-MM-DD
	LocalTime   string            `json:"localTime"` // HH:MM
	ScheduledAt int64             `json:"scheduledAt"`
}

type SequencePreview struct {
	Sequence ActiveSequence  `json:"sequence"`
	Timeline []TimelinePoint `json:"timeline"`
	Warnings []string        `json:"warnings,omitempty"`
}

type ExclusiveWindowInfo struct {
	Active    bool   `json:"active"`
	BlockID   string `json:"blockId,omitempty"`
	BlockName string `json:"blockName,omitempty"`
	Kind      string `json:"kind,omitempty"`
	EndsAt    int64  `json:"endsAt,omitempty"`
}

type Plan struct {
	Ephemeral bool        `json:"ephemeral,omitempty"`
	ID        string      `json:"id"`
	Kind      PlanKind    `json:"kind"`
	Name      string      `json:"name"`
	Revision  int         `json:"revision"`
	Entries   []PlanEntry `json:"entries"`
	UpdatedAt int64       `json:"updatedAt"`
}

type Schedule struct {
	ID             string `json:"id"`
	PlanID         string `json:"planId"`
	Enabled        bool   `json:"enabled"`
	Timezone       string `json:"timezone"`
	CatchupSec     int    `json:"catchupSec"`
	LastExpandedAt int64  `json:"lastExpandedAt"`
	Revision       int    `json:"revision"`
}

type PlanWithSchedule struct {
	Plan     Plan      `json:"plan"`
	Schedule *Schedule `json:"schedule,omitempty"`
}

// CompiledTask is the immutable ephemeral execution manifest produced from a RunSnapshot.
type CompiledStep struct {
	Ordinal        int    `json:"ordinal"`
	StepInstanceID string `json:"stepInstanceId"`
	DefinitionID   string `json:"definitionId"`
	MAAType        string `json:"maaType"`
	DisplayName    string `json:"displayName"`
}

type CompiledTask struct {
	TOML           string         `json:"toml"`
	Steps          []CompiledStep `json:"steps"`
	PostAction     PostAction     `json:"postAction"`
	NeedsGameStart bool           `json:"needsGameStart"`
	RawSource      bool           `json:"rawSource"`
}

type RunSnapshot struct {
	TaskID        string             `json:"taskId,omitempty"`
	TaskName      string             `json:"taskName"`
	TaskRevision  int                `json:"taskRevision"`
	Mode          TaskMode           `json:"mode"`
	SchemaVersion int                `json:"schemaVersion"`
	Visual        *VisualTaskPayload `json:"visual,omitempty"`
	RawTOML       string             `json:"rawToml,omitempty"`
	Compiled      *CompiledTask      `json:"compiled,omitempty"`
}

type Run struct {
	ID           string    `json:"id"`
	Origin       RunOrigin `json:"origin"`
	ScheduleID   string    `json:"scheduleId,omitempty"`
	EntryPath    string    `json:"entryPath,omitempty"`
	ScheduledAt  *int64    `json:"scheduledAt,omitempty"`
	ExpiresAt    *int64    `json:"expiresAt,omitempty"`
	RequestKey   string    `json:"requestKey,omitempty"`
	SnapshotJSON string    `json:"snapshotJson,omitempty"`
	SnapshotHash string    `json:"snapshotHash"`
	Status       RunStatus `json:"status"`
	AvailableAt  int64     `json:"availableAt"`
	CreatedAt    int64     `json:"createdAt"`
	FinishedAt   *int64    `json:"finishedAt,omitempty"`
}

type Attempt struct {
	ID           string        `json:"id"`
	RunID        string        `json:"runId"`
	AttemptNo    int           `json:"attemptNo"`
	BundleID     string        `json:"bundleId"`
	OperationID  string        `json:"operationId"`
	Phase        string        `json:"phase"`
	Status       AttemptStatus `json:"status"`
	StartedAt    int64         `json:"startedAt"`
	FinishedAt   *int64        `json:"finishedAt,omitempty"`
	ExitCode     *int          `json:"exitCode,omitempty"`
	FailureClass string        `json:"failureClass,omitempty"`
	EvidencePath string        `json:"evidencePath,omitempty"`
}

type StepResult struct {
	AttemptID      string         `json:"attemptId"`
	Ordinal        int            `json:"ordinal"`
	StepInstanceID string         `json:"stepInstanceId"`
	TaskType       string         `json:"taskType"`
	DisplayName    string         `json:"displayName"`
	Status         StepStatus     `json:"status"`
	Confidence     StepConfidence `json:"confidence"`
	StartedAt      *int64         `json:"startedAt,omitempty"`
	FinishedAt     *int64         `json:"finishedAt,omitempty"`
	ResultJSON     string         `json:"resultJson,omitempty"`
}

type Intervention struct {
	ID         string `json:"id"`
	AttemptID  string `json:"attemptId,omitempty"`
	Ordinal    *int   `json:"ordinal,omitempty"`
	Kind       string `json:"kind"`
	OccurredAt int64  `json:"occurredAt"`
}

type Incident struct {
	ID           string `json:"id"`
	AttemptID    string `json:"attemptId,omitempty"`
	UpdateID     string `json:"updateId,omitempty"`
	Category     string `json:"category"`
	Severity     string `json:"severity"`
	Summary      string `json:"summary"`
	EvidencePath string `json:"evidencePath,omitempty"`
	CreatedAt    int64  `json:"createdAt"`
	ResolvedAt   *int64 `json:"resolvedAt,omitempty"`
}

type DeviceStateRecord struct {
	StateVersion    int64            `json:"stateVersion"`
	DeviceState     DevicePowerState `json:"deviceState"`
	Operation       OperationKind    `json:"operation"`
	OperationID     string           `json:"operationId,omitempty"`
	ActiveAttemptID string           `json:"activeAttemptId,omitempty"`
	KeepAlive       bool             `json:"keepAlive"`
	PowerPolicy     PowerPolicy      `json:"powerPolicy"`
	GraceUntil      *int64           `json:"graceUntil,omitempty"`
	ReconnectUntil  *int64           `json:"reconnectUntil,omitempty"`
	UpdatedAt       int64            `json:"updatedAt"`
}

type LeaseInfo struct {
	LeaseID     string `json:"leaseId"`
	ClientID    string `json:"clientId"`
	ScreenURL   string `json:"screenUrl"`
	CreatedAt   int64  `json:"createdAt"`
	ExpiresAt   int64  `json:"expiresAt"`
	GameStarted bool   `json:"gameStarted"`
}

type LiveStepProgress struct {
	AttemptID   string         `json:"attemptId"`
	RunID       string         `json:"runId"`
	TaskName    string         `json:"taskName"`
	Ordinal     int            `json:"ordinal"`
	TotalSteps  int            `json:"totalSteps"`
	DisplayName string         `json:"displayName"`
	TaskType    string         `json:"taskType"`
	Status      StepStatus     `json:"status"`
	Confidence  StepConfidence `json:"confidence"`
	StartedAt   int64          `json:"startedAt"`
	ElapsedSec  int64          `json:"elapsedSec"`
	Steps       []StepResult   `json:"steps"`
}

type RunSummary struct {
	ID             string       `json:"id"`
	TaskName       string       `json:"taskName"`
	Origin         RunOrigin    `json:"origin"`
	Status         RunStatus    `json:"status"`
	CreatedAt      int64        `json:"createdAt"`
	FinishedAt     *int64       `json:"finishedAt,omitempty"`
	DurationSec    int64        `json:"durationSec"`
	CompletedSteps int          `json:"completedSteps"`
	TotalSteps     int          `json:"totalSteps"`
	IncidentID     string       `json:"incidentId,omitempty"`
	LatestAttempt  *Attempt     `json:"latestAttempt,omitempty"`
	Steps          []StepResult `json:"steps,omitempty"`
}

type PRTSStageDrop struct {
	Stage    string `json:"stage"`
	Material string `json:"material"`
	Special  string `json:"special,omitempty"`
}

type DailyTip struct {
	Code        string          `json:"code"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	Source      string          `json:"source"` // builtin | prts
	StageDrops  []PRTSStageDrop `json:"stageDrops,omitempty"`
}

type OverviewSnapshot struct {
	Device            DeviceStateRecord    `json:"device"`
	Capabilities      Capabilities         `json:"capabilities"`
	ActiveLeaseCount  int                  `json:"activeLeaseCount"`
	GraceRemainingSec int                  `json:"graceRemainingSec"`
	LiveProgress      *LiveStepProgress    `json:"liveProgress,omitempty"`
	ExclusiveWindow   *ExclusiveWindowInfo `json:"exclusiveWindow,omitempty"`
	QueuedCount       int                  `json:"queuedCount"`
	RecentRuns        []RunSummary         `json:"recentRuns"`
	DailyTips         []DailyTip           `json:"dailyTips"`
	ServerTime        int64                `json:"serverTime"`
}

type SSEEvent struct {
	Seq       int64  `json:"seq"`
	Type      string `json:"type"`
	Timestamp int64  `json:"timestamp"`
	Payload   any    `json:"payload"`
}

// Adapter & Cross-Module Interfaces.

type EventPublisher interface {
	Publish(eventType string, payload any)
}

type DeviceProbe struct {
	ContainerRunning bool
	ScreenRunning    bool
	ADBConnected     bool
	BootCompleted    bool
}

type PrelaunchResult struct {
	Tries       int
	Crashes     int
	ConfirmedOK bool
	Detail      string
}

type VolumeState struct {
	Level int  `json:"level"`
	Max   int  `json:"max"`
	Muted bool `json:"muted"`
}

type DeviceFileEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	IsDir   bool   `json:"isDir"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"modTime,omitempty"`
}

type DeviceAdapter interface {
	Capabilities(ctx context.Context) Capabilities
	Probe(ctx context.Context) (DeviceProbe, error)
	BootAndWait(ctx context.Context) error
	LaunchGame(ctx context.Context, pkg, activity string) error
	PrelaunchGame(ctx context.Context, pkg, activity string, maxTries int) (PrelaunchResult, error)
	ForceStopGame(ctx context.Context, pkg string) error
	StartScreenServer(ctx context.Context) error
	StopScreenServer(ctx context.Context) error
	Shutdown(ctx context.Context) error
	Tap(ctx context.Context, x, y int) error
	Swipe(ctx context.Context, x1, y1, x2, y2, durationMs int) error
	CaptureScreenshot(ctx context.Context, destPath string) error
	CaptureLogcat(ctx context.Context, destPath string, lines int) error
	GetVolume(ctx context.Context) (VolumeState, error)
	AdjustVolume(ctx context.Context, action string, level *int) (VolumeState, error)
	SendKeyEvent(ctx context.Context, key string) error
	ListFiles(ctx context.Context, dir string) ([]DeviceFileEntry, error)
	PushFile(ctx context.Context, localPath, remotePath string) error
	PullFile(ctx context.Context, remotePath, localPath string) error
}

type StepEventKind string

const (
	StepEventStart     StepEventKind = "start"
	StepEventCompleted StepEventKind = "completed"
	StepEventError     StepEventKind = "error"
	StepEventStopped   StepEventKind = "stopped"
	StepEventLogLine   StepEventKind = "log"
)

type StepEvent struct {
	Kind       StepEventKind
	Ordinal    int
	TaskType   string
	Confidence StepConfidence
	Line       string
	Timestamp  int64
}

type ExecutionRequest struct {
	AttemptID  string
	RunID      string
	Compiled   CompiledTask
	BundleID   string
	ADBAddress string
	AttemptDir string
	DryRunOnly bool
}

type ExecutionOutcome struct {
	ExitCode      int
	SummaryText   string
	CompletedCnt  int
	ErrorCnt      int
	DegradedParse bool
	FailureClass  string
	StepResults   []StepResult
}

type MAAExecutor interface {
	ActiveBundleID(ctx context.Context) (string, error)
	DryRun(ctx context.Context, tomlContent string) (string, error)
	Run(ctx context.Context, req ExecutionRequest, onEvent func(StepEvent)) (ExecutionOutcome, error)
}

type TaskCompiler interface {
	CompileSnapshot(snap RunSnapshot) (CompiledTask, error)
}

type IncidentCollectRequest struct {
	UpdateID   string
	AttemptID  string
	RunID      string
	Category   string
	Severity   string
	Summary    string
	AttemptDir string
}

type IncidentCollector interface {
	Collect(ctx context.Context, req IncidentCollectRequest) (*Incident, error)
}

type CoordinatorService interface {
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
	Snapshot(ctx context.Context) (OverviewSnapshot, error)
	OpenGame(ctx context.Context, clientID string) (LeaseInfo, error)
	OpenScreen(ctx context.Context, clientID string) (LeaseInfo, error)
	OpenVM(ctx context.Context) error
	ShutdownVM(ctx context.Context) error
	LaunchGameOnDevice(ctx context.Context) error
	GetVolume(ctx context.Context) (VolumeState, error)
	AdjustVolume(ctx context.Context, action string, level *int) (VolumeState, error)
	SendKeyEvent(ctx context.Context, key string) error
	ListDeviceFiles(ctx context.Context, dir string) ([]DeviceFileEntry, error)
	PushDeviceFile(ctx context.Context, localPath, remotePath string) error
	PullDeviceFile(ctx context.Context, remotePath, localPath string) error
	HeartbeatLease(ctx context.Context, leaseID string) (LeaseInfo, error)
	ReleaseLease(ctx context.Context, leaseID string) error
	SetKeepAlive(ctx context.Context, enabled bool) error
	SetPowerPolicy(ctx context.Context, policy PowerPolicy) error
	SetPanelActive(active bool)
	SetGraceDuration(d time.Duration)
	TriggerDrain(ctx context.Context) error
	CancelActiveRun(ctx context.Context, retainLeaseID string) error
	RecordIntervention(ctx context.Context, kind string) error
	AcquireUpdateSlot(ctx context.Context, reason string) (release func(), err error)
}

// DateScheduleEntry also accepts the original PlanEntry calendar representation.
type DateScheduleEntry = PlanEntry

type DateScheduleInstance struct {
	ID        string              `json:"id"`
	Name      string              `json:"name"`
	StartDate string              `json:"startDate"`
	EndDate   string              `json:"endDate"`
	Entries   []DateScheduleEntry `json:"entries"`
	Consumed  bool                `json:"consumed"`
	CreatedAt int64               `json:"createdAt"`
}
type PRTSEvent struct {
	ID         string          `json:"id"`
	Title      string          `json:"title"`
	Category   string          `json:"category"`
	StartDate  string          `json:"startDate"`
	EndDate    string          `json:"endDate"`
	Color      string          `json:"color"`
	Status     string          `json:"status"`
	URL        string          `json:"url"`
	StageDrops []PRTSStageDrop `json:"stageDrops,omitempty"`
}
