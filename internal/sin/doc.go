// Package sin is the chat loop: one session log, one provider, a tool registry
// and the prompts that tie them together.
//
// It is a port of sin's core without its UI. The loop owns the conversation and
// nothing else: the view reads the log, the harness reports what it did through
// callbacks, and the host supplies the two coupled pieces.
//
//   - A Runner says where a command actually runs. LocalRunner forks it, and is
//     the default. A host may also implement ShelfRunner, which gets the shelf
//     tool.
//   - A Hooks implementation carries status and box posts. NopHooks is inert.
//   - An Asker puts a question to the operator. Without one there is no ask
//     tool, and a turn that runs out of rounds cannot ask to carry on: it hands
//     off and returns that as a truncated turn.
//
// The package imports no other package of this module, so it builds and tests
// alone.
package sin
