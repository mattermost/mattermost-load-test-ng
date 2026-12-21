# SimulController Configuration

## MinIdleTimeMs

*int*

The minium amount of time (in milliseconds) the controlled users will wait between actions.

## AvgIdleTimeMs

*int*

The average amount of time (in milliseconds) the controlled users will wait between actions.

## Only

*[]string*

An allowlist of actions: if it is not empty, the actions it does not match are turned off. See [Choosing the actions](#choosing-the-actions).

## Enable

*[]string*

Actions to turn on, such as the ones of a plugin (`"playbooks:*"`). They take the weight given in [`Weights`](#weights), or 1 if there is none. It also brings back the actions that `Only` left out, with their weight.

## Disable

*[]string*

Actions to turn off.

## Weights

*map[string]float64*

The weight of actions, by exact name or by prefix. A weight of 0 turns the action off, and any other turns it on. It is applied last, so it wins over the other three. When several names match an action, the exact name wins over a prefix, and the longer prefix over a shorter one.

## Choosing the actions

Actions are named `<prefix>:<name>`: the core actions are `core:CreatePost`, `core:SwitchChannel`..., and the ones of a plugin start with its ID. Each action has a weight, which is how often it is picked relative to the others: an action with a weight of 2 is picked twice as often as one with a weight of 1, and one with a weight of 0 is never picked.

`Only`, `Enable`, `Disable` and `Weights` take exact names (`core:CreatePost`), prefixes that select all the actions of an owner (`playbooks:*`) and `*`, which selects everything. The weights start from the ones the actions are registered with, which for the core actions are the ones the simulation has always used, and the plugin actions are off. Then the selection is applied in this order:

1. `Only` turns off everything it does not match.
2. `Enable` turns on the actions that are off.
3. `Disable` turns actions off.
4. `Weights` sets weights.

```json
{
  "Only": ["core:*"],
  "Enable": ["playbooks:*"],
  "Disable": ["core:FullReload"],
  "Weights": {"core:CreatePost": 8.0, "playbooks:*": 3.0}
}
```

An empty selection runs the core actions with their default weights, as before. The selection is resolved once, when the controller is created, and it cannot be changed during a test. The controller does not start if a name does not match any action, if a weight is negative or if no action is left to pick: the error says which setting has the problem. Actions that need a newer server than the one under test are left out.

Run `ltctl loadtest actions list --controller-config <file>` to see what a configuration resolves to: the weight and share of every action.

Every agent of a test gets the same configuration from the coordinator, and logs the actions it resolved, with their weights and shares, when its first user starts.

### Presets

[`config/presets`](../../config/presets) has starting points for common cases. They are plain files, copied and edited, not code: each is a fragment of this configuration, so it can be used as it is (`--controller-config config/presets/read-heavy.json`) or have its keys copied into your own file.

| File | What it runs |
|---|---|
| `chat-core.json` | Only everyday chat actions, at their default weights. |
| `read-heavy.json` | The default mix with much less writing and much more reading. |
| `threads-heavy.json` | Mostly threads, with some posting and navigation. |
| `playbooks.json` | The default mix plus the Playbooks actions. |
| `agents.json` | The default mix plus the Agents actions. |

The names of the core actions used to have no prefix. They are still accepted: `"CreatePost"` is `"core:CreatePost"`.

## EnabledPlugins

*[]string*

List of Mattermost plugin manifest IDs whose standalone simulator actions are registered when the controller starts. Actions from enabled plugins appear in logs, coordinator metrics, and rate injection keyed as `<pluginId>:<ActionName>` (see `mattermost-ai` below).

This is the same as adding `"<pluginId>:*"` to `Enable`, with the frequency each plugin gives to its actions as their weight. Use `Weights` to give them another weight, or `Disable` to turn some of them off. Plugin actions can also be turned on with `Enable` or `Weights` without listing the plugin here.

Including a plugin ID here only affects **what the load-test simulator runs**—the Mattermost deployment must still have that plugin installed and enabled (see deployer [`MattermostPlugins`](deployer.md#mattermostplugins) in Terraform / deployer docs).

### `mattermost-ai` (Agents)

When `mattermost-ai` is listed, load-test-ng adds the Agents plugin’s simulative actions: `mattermost-ai:AskAgentChannelMention` and `mattermost-ai:AskAgentDM`. Names are prefixed by the framework; action `Name` values defined in Agents do **not** include the plugin ID.

**Frequency semantics**

Each plugin action’s `frequency` is a **relative weight** (see [Choosing the actions](#choosing-the-actions)) in the same weighted action picker as built-in simulator actions—not a standalone global probability. For example, the core action `CreatePost` uses frequency `1.0`, so Agents defaults of `0.001`, `0.005`, or `0.01` correspond to roughly one-thousandth, five-thousandths, or one-hundredth of `CreatePost`’s weight before considering every other action in the list.

Use [coverage-frequency.md](../coverage-frequency.md) to refine frequencies after collecting roughly a week of telemetry (Prometheus / Grafana ratios).

**Agents-specific configuration**

Agents load-test behavior is configured by the Agents `loadtest` package, not `simulcontroller` JSON:

- Defaults apply when `./config/mattermost-ai-loadtest.json` does not exist and `MM_AGENTS_LOADTEST_CONFIG` is unset.
- Set `MM_AGENTS_LOADTEST_CONFIG` to an absolute path to override the JSON file used for Agents trigger frequencies, `triggerMode`, `agentUsername`, and related fields.
