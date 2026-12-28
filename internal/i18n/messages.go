package i18n

// Messages are all texts of one language. Command and flag names, config keys
// and file names stay as they are in every language.
type Messages struct {
	Lang    Lang
	Common  CommonText
	Usage   UsageText
	Flags   FlagText
	Run     RunText
	Show    ShowText
	Init    InitText
	Doctor  DoctorText
	Record  RecordText
	Trace   TraceText
	Finding FindingText
	Hint    HintText
}

// CommonText is used by several commands.
type CommonText struct {
	Symlink, HostAccess                                                                   string
	UnknownLanguage, UnknownCommand, UnexpectedArgument, Hint, Warning, Note, Interrupted string
}

// UsageText are the help texts, one block per command.
type UsageText struct {
	Main, Run, UI, Show, Accept, Record, Import, Report, Trace string
	// Flags is the heading for commands without a description.
	Flags string
}

// FlagText describes the flags. The word in backquotes names the argument.
type FlagText struct {
	Default, Config, JSON, Base, Head, DoctorBase, Reason, Format, Output, Key    string
	TraceRef, RecordRef, TraceRecord, Port, ForceScenario, ForceConfig, Host, Dir string
	Queries, Watch, UIPort, NoOpen                                                string
}

// RunText covers run, accept, report and up.
type RunText struct {
	Breaking, Warning, Harmless string // the severities, as labels

	NoDifference, Differ, Accepted, Unstable, HarmlessCount Plural
	Unused, Details, Report, DetailsCommand                 string

	Pulling, Comparing, Confirming, Chance, Uncommitted, ScenariosOrCommand string

	SameCommit, Starting, PressCtrlC, Stopping string
	Waiting, Reusing, OpenLink, Incomplete     string
	NoTestRequest, ReportFormat, OverBudget    string

	UploadNotFile, UploadTooLarge, AnswerTooLarge, CutOff string
}

// ShowText covers show and accept.
type ShowText struct {
	ResultChanged, NothingToAccept                                                    string
	NothingFound, AcceptedTitle, UnstableTitle, Request, Status, NotReached, Intended string
	NeedFinding, NeedReason, Accepted, Commit, NoResult, NoFinding                    string
}

// InitText covers init.
type InitText struct {
	Exists, Unexpected, Found, NoneWorks, Wrote           string
	WroteScenario                                         Plural
	Next, TablesMissing, NeedsVariable, TooManyVariables  string
	Trying, It, DatabaseFrom, And                         string
	NothingDetected, ManyPrograms, UnknownProjectLanguage string
}

// DoctorText covers doctor. Stages such as "build" are config keys.
type DoctorText struct {
	OK, Warn, Fail string

	Config, Scenarios, Docker, Git, Compares, Image, Recordings, Cleanup, Requests, Started string
	ScenarioCount, ReadyNotSet, ReadyAdvice                                                 string
	Sent                                                                                    Plural
	StopsAt, Answers, StillBusy, BusyAdvice                                                 string
	Refused                                                                                 Plural
	RefusedAdvice, NoDatabase, NoDatabaseAdvice                                             string
	ComposeWithout, ComposePort, ComposePortAdvice                                          string
	ComposeServices                                                                         Plural
	Problems                                                                                Plural
}

// RecordText covers record and import.
type RecordText struct {
	Recording, Checking, Replayed, Stops string
	Different, AllSame                   Plural
	Wrote, Secrets                       Plural
	Took                                 string
	Skipped                              Plural
	TryIt, NeedImport, OneName, BadName  string
	ScenarioExists, RequestNotRecorded   string
}

// TraceText covers trace and the statements of up.
type TraceText struct {
	Starting, Recorded, NoScenarios, Outside, DidNotEnd        string
	NoAnswer, StillBusy, Stopped, Response, Times, Wrote, Late string
	NotRecorded, ConnectionClosed, Error, NothingToRecord      string
}

// FindingText has one sentence per kind of finding.
type FindingText struct {
	Status, Succeeds, NoAnswer, FieldMissing, FieldNull, FieldType, FieldNew, Value string
	ListLength, ListOrder, Body, HeaderMissing, HeaderNew, Header, Identity         string
	WriteLost, WriteNew, WriteChanged, WriteValue, WriteRows, Repeated, QueryError  string
	Tests, Queries, ColumnNew, CallLost, CallNew, CallCount, CallValue, Stops       string
	Times                                                                           Plural
}

// HintText is the advice for common failures.
type HintText struct {
	DockerStopped, DockerMissing, TLS, Embed, NoTable, TableExists, Extension, NodeModule string
	PythonModule, Command, FixedPort, PassPort, Redis, Shallow, DefaultBranch, NotGit     string
	Variable                                                                              string
}
