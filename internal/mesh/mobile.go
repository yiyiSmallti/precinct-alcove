package mesh

// Workspace paths are slash-separated relative paths, including on Windows.
const (
	MethodTaskSendFiles   = "remote.task.sendFiles"
	MethodFilesList       = "remote.files.list"
	MethodFilesSearch     = "remote.files.search"
	MethodFilesRead       = "remote.files.read"
	MethodFilesWrite      = "remote.files.write"
	MethodGitStatus       = "remote.git.status"
	MethodGitStage        = "remote.git.stage"
	MethodGitCommit       = "remote.git.commit"
	MethodGitPush         = "remote.git.push"
	MethodPRList          = "remote.pr.list"
	MethodPRMerge         = "remote.pr.merge"
	MethodAutomationList  = "remote.automation.list"
	MethodAutomationPause = "remote.automation.setPaused"
	MethodBotList         = "remote.bot.list"
	MethodBotSkills       = "remote.bot.skills"
	MethodBotSave         = "remote.bot.save"
	MethodUsage           = "remote.usage"
	// Voice input recognized on the computer, as its own voice settings say.
	MethodVoiceStatus     = "remote.voice.status"
	MethodVoiceTranscribe = "remote.voice.transcribe"
)

type MobileAttachment struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}
