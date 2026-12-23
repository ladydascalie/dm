package clidoc

// actionSample is one dm exec body: the action name and a minimal JSON object
// that carries only the fields that action needs.
type actionSample struct {
	name    string
	example string
}

// actionExamples is the reference sample for every action in manActionNames,
// in the same order the man page lists them. The ids are the ones dm hands out
// in a fresh session: w1p1 for a pane, w1 for a window, s1 for a workspace, and
// w1p1/w1p2 for a split pair. The reply fields are left out, and so is any
// field the action reads with a working default. keys and data hold raw bytes,
// so their JSON is a base64 string: "Aw==" is ctrl+c.
var actionExamples = []actionSample{
	{"ping", `{"action":"ping"}`},
	{"term-colours", `{"action":"term-colours","fg":"#c0c0c0","bg":"#101010"}`},
	{"stats", `{"action":"stats"}`},
	{"list", `{"action":"list"}`},
	{"read", `{"action":"read","target":"w1p1"}`},
	{"screen", `{"action":"screen","target":"w1p1"}`},
	{"history", `{"action":"history","target":"w1p1","count":200}`},
	{"yank", `{"action":"yank","target":"w1p1"}`},
	{"replay", `{"action":"replay","target":"w1p1"}`},
	{"status", `{"action":"status","target":"w1p1"}`},

	{"write-to", `{"action":"write-to","target":"w1p1","msg":"go test ./...","enter":true}`},
	{"exec", `{"action":"exec","target":"w1p1","msg":"go test ./..."}`},
	{"keys", `{"action":"keys","target":"w1p1","keys":"Aw=="}`},

	{"split", `{"action":"split","target":"w1p1","dir":"right","argv":["htop"]}`},
	{"zoom-pane", `{"action":"zoom-pane"}`},
	{"set-rail", `{"action":"set-rail","index":30}`},
	{"reload", `{"action":"reload"}`},
	{"restart", `{"action":"restart"}`},
	{"resize-split", `{"action":"resize-split","target":"w1p1","other":"w1p2","ratio":0.7}`},

	{"focus", `{"action":"focus","target":"w1p2"}`},
	{"focus-dir", `{"action":"focus-dir","dir":"left"}`},
	{"next-pane", `{"action":"next-pane"}`},
	{"prev-pane", `{"action":"prev-pane"}`},
	{"close-pane", `{"action":"close-pane","target":"w1p1"}`},

	{"close-window", `{"action":"close-window","target":"w1"}`},
	{"new-window", `{"action":"new-window","target":"s1","name":"build"}`},
	{"next-window", `{"action":"next-window"}`},
	{"prev-window", `{"action":"prev-window"}`},
	{"select-window", `{"action":"select-window","index":2}`},

	{"new-workspace", `{"action":"new-workspace","name":"build"}`},
	{"next-workspace", `{"action":"next-workspace"}`},
	{"prev-workspace", `{"action":"prev-workspace"}`},
	{"list-workspaces", `{"action":"list-workspaces"}`},

	{"list-panes", `{"action":"list-panes"}`},
	{"pane", `{"action":"pane","target":"w1p1"}`},
	{"toggle-fold", `{"action":"toggle-fold","target":"w1"}`},
	{"set-pane-name", `{"action":"set-pane-name","target":"w1p1","name":"tests"}`},

	{"focus-window", `{"action":"focus-window","target":"w1"}`},
	{"focus-workspace", `{"action":"focus-workspace","target":"s1"}`},
	{"close-workspace", `{"action":"close-workspace","target":"s1"}`},

	{"rename-window", `{"action":"rename-window","target":"w1","name":"build"}`},
	{"swap-panes", `{"action":"swap-panes","target":"w1p1","dir":"left"}`},
	{"move-pane", `{"action":"move-pane","target":"w1p1","other":"w1p2","dir":"right"}`},
	{"move-window", `{"action":"move-window","target":"w1","dir":"down"}`},
	{"move-workspace", `{"action":"move-workspace","target":"s1","dir":"down"}`},
	{"select-layout", `{"action":"select-layout","layout":"next"}`},
	{"layout", `{"action":"layout"}`},
	{"web-info", `{"action":"web-info"}`},
	{"synchronize-panes", `{"action":"synchronize-panes","on":true}`},
	{"scroll-layout", `{"action":"scroll-layout","on":true}`},
	{"float-open", `{"action":"float-open","float":"f1","target":"w1p1","command":"tig"}`},
	{"float-close", `{"action":"float-close","float":"f1"}`},
	{"shelve-pane", `{"action":"shelve-pane","target":"w1p1"}`},
	{"pop-pane", `{"action":"pop-pane","target":"w1p1"}`},

	{"rename-workspace", `{"action":"rename-workspace","target":"s1","name":"build"}`},
	{"set-project", `{"action":"set-project","target":"s1","name":"dm"}`},

	{"msg-post", `{"action":"msg-post","res":{"key":"build","state":"done","msg":"all green"}}`},
	{"msg-list", `{"action":"msg-list","res":{"key":"build","limit":20}}`},
	{"msg-clear", `{"action":"msg-clear","res":{"key":"build"}}`},
	{"msg-wait", `{"action":"msg-wait","res":{"key":"build","state":"done","timeoutMs":60000}}`},
	{"msg-sub", `{"action":"msg-sub","res":{"keyPrefix":"lane/","afterSeq":0}}`},
	{"msg-watchers", `{"action":"msg-watchers","res":{}}`},
	{"msg-schema", `{"action":"msg-schema","res":{}}`},

	{"secret-register", `{"action":"secret-register","name":"gh-cli","tool":"op","ref":"op://Personal/gh/token"}`},
	{"secret-list", `{"action":"secret-list"}`},
	{"secret-revoke", `{"action":"secret-revoke","name":"gh-cli"}`},
	{"secret-use", `{"action":"secret-use","name":"gh-cli"}`},
	{"secret-hydrate", `{"action":"secret-hydrate","name":"gh-cli","path":"/home/you/.config/gh/token"}`},
	{"secret-type", `{"action":"secret-type","name":"gh-cli","target":"w1p1"}`},
	{"secret-sync", `{"action":"secret-sync","path":"/home/you/src/proj/.dm-secrets.kdl","trust":true}`},

	{"ask-open", `{"action":"ask-open","target":"w1p1","res":{"toolCallId":"toolu_1","questions":[{"question":"Which base?","header":"base","options":[{"label":"main"}]}]}}`},
	{"ask-await", `{"action":"ask-await","target":"a1","res":{"timeoutMs":25000}}`},
	{"ask-answer", `{"action":"ask-answer","target":"a1","res":{"items":[{"questionIndex":0,"optionIndexes":[0]}]}}`},
	{"ask-close", `{"action":"ask-close","target":"a1"}`},
	{"ask-list", `{"action":"ask-list"}`},

	{"form-open", `{"action":"form-open","target":"w1p1","res":{"title":"Project colour","askedBy":"pi","fields":[{"name":"project","kind":"text","label":"Project","value":"dm","required":true}]}}`},
	{"form-await", `{"action":"form-await","target":"f1","res":{"timeoutMs":25000}}`},
	{"form-answer", `{"action":"form-answer","target":"f1","res":{"values":{"project":"dm"}}}`},
	{"form-close", `{"action":"form-close","target":"f1"}`},
	{"form-list", `{"action":"form-list"}`},
}

// actionExampleOf returns the example body for an action name.
func actionExampleOf(name string) (string, bool) {
	for _, e := range actionExamples {
		if e.name == name {
			return e.example, true
		}
	}
	return "", false
}

// actionExample returns the example body for an action name, falling back to a
// bare action object when the tables carry no example for it.
func actionExample(name string) string {
	if ex, ok := actionExampleOf(name); ok {
		return ex
	}
	return `{"action":"` + name + `"}`
}
