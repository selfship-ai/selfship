const form = document.getElementById("settings-form");
const agents = JSON.parse(form.dataset.agents || "[]");
const savedCustom = {
  command: form.dataset.customCommand || "",
  args: form.dataset.customArgs || "",
};
const agentSel = document.getElementById("agent");
const modelSel = document.getElementById("agent-model");
const modelSelectLabel = document.getElementById("model-select-label");
const modelText = document.getElementById("model-text-label");
const modelInput = document.getElementById("agent-model-text");
const note = document.getElementById("agent-note");
const status = document.getElementById("agent-status");
const refreshRow = document.getElementById("model-refresh");
const refreshButton = document.getElementById("refresh-models");
const refreshNote = document.getElementById("model-refresh-note");
const refreshHint = "Asks this agent for the model ids it can run.";
const commandLabel = document.getElementById("command-label");
const argsLabel = document.getElementById("args-label");
const commandInput = document.getElementById("command");
const argsInput = document.getElementById("args");
const agentKeyLabel = document.getElementById("agent-key-label");
const agentKeyName = document.getElementById("agent-key-name");
const agentKeyInput = document.getElementById("agent-key");
const agentKeyHint = document.getElementById("agent-key-hint");
let agentKeyFor = "";
const agentKeyCopy = {
  cursor: {
    name: "API key",
    hint: "A user API key from Cursor Dashboard → API Keys, or an Enterprise service account key. Stored in ~/.selfship/sship-oss/evaluation_cursor_key, not in config.yml.",
  },
  claude_code: {
    name: "Setup token",
    hint: "Run claude setup-token and paste the token. It works on Pro, Max, Team, and Enterprise. A Console key starting with sk-ant-api is accepted too. Stored in ~/.selfship/sship-oss/evaluation_claude_key, not in config.yml.",
  },
};

function setNamed(input, name, on) {
  if (on) input.name = name;
  else input.removeAttribute("name");
}

function fillModels() {
  const id = agentSel.value;
  const custom = id === "custom";
  const agent = agents.find((item) => item.ID === id || item.id === id);
  const command = !custom && agent && (agent.Command || agent.command) ? agent.Command || agent.command : "";
  const args = !custom && agent && (agent.Args || agent.args) ? agent.Args || agent.args : "";
  commandLabel.hidden = custom ? false : command === "";
  argsLabel.hidden = custom ? false : args === "";
  commandInput.readOnly = !custom;
  argsInput.readOnly = !custom;
  if (custom) {
    commandInput.value = savedCustom.command;
    argsInput.value = savedCustom.args;
  } else {
    commandInput.value = command;
    argsInput.value = args;
  }
  setNamed(commandInput, "command", custom);
  setNamed(argsInput, "args", custom);
  const models = agent && (agent.Models || agent.models) ? agent.Models || agent.models : [];
  const current = modelSel.value || modelInput.value;
  modelSel.replaceChildren();
  const typed = !agent || models.length === 0;
  modelSelectLabel.hidden = typed;
  modelText.hidden = !typed;
  setNamed(modelSel, "agent_model", !typed);
  setNamed(modelInput, "agent_model_text", typed);
  if (!typed) {
    for (const model of models) {
      const opt = document.createElement("option");
      opt.value = model;
      opt.textContent = model;
      if (model === current) opt.selected = true;
      modelSel.appendChild(opt);
    }
  }
  const canRefresh = custom || (agent && (agent.Refresh || agent.refresh));
  refreshRow.hidden = !canRefresh;
  const needsKey = !custom && agent && (agent.needsKey || agent.NeedsKey);
  agentKeyLabel.hidden = !needsKey;
  agentKeyHint.hidden = !needsKey;
  setNamed(agentKeyInput, "agent_key", needsKey);
  if (needsKey) {
    const copy = agentKeyCopy[id] || agentKeyCopy.cursor;
    agentKeyName.textContent = copy.name;
    agentKeyHint.textContent = copy.hint;
    const saved = agent.keySaved || agent.KeySaved;
    agentKeyInput.placeholder = saved ? "Saved. Leave blank to keep it." : "Required";
    if (agentKeyFor !== id) {
      agentKeyInput.value = "";
      agentKeyFor = id;
    }
  } else {
    agentKeyFor = "";
  }
  refreshNote.textContent = refreshHint;
  status.replaceChildren();
  if (custom) {
    note.textContent = "Any command that speaks ACP over stdio. Selfship does not give it files, a terminal, or MCP servers.";
  } else if (agent) {
    const callable = agent.Callable ?? agent.callable;
    const pill = document.createElement("span");
    pill.className = callable ? "settings-badge settings-badge--ok" : "settings-badge settings-badge--bad";
    pill.textContent = callable ? "Ready" : "Unavailable";
    status.appendChild(pill);
    note.textContent = agent.Reason || agent.reason || "";
  } else {
    note.textContent = "";
  }
}

function applyMode() {
  const mode = document.querySelector("input[name=mode]:checked");
  const tool = !mode || mode.value === "tool";
  document.getElementById("panel-tool").hidden = !tool;
  document.getElementById("panel-openai").hidden = tool;
}

commandInput.addEventListener("input", () => {
  if (!commandInput.readOnly) savedCustom.command = commandInput.value;
});
argsInput.addEventListener("input", () => {
  if (!argsInput.readOnly) savedCustom.args = argsInput.value;
});
async function refreshModels() {
  const id = agentSel.value;
  refreshButton.disabled = true;
  refreshNote.textContent = "Asking the agent…";
  const body = new URLSearchParams();
  body.set("tool", id);
  if (id === "custom") {
    body.set("command", commandInput.value);
    body.set("args", argsInput.value);
  } else if (!agentKeyLabel.hidden) {
    const typed = agentKeyInput.value.trim();
    if (typed) body.set("agent_key", typed);
  }
  const previous = modelSel.value || modelInput.value;
  try {
    const res = await fetch("/settings/models/refresh", { method: "POST", body });
    const data = await res.json();
    if (!res.ok || data.error) {
      refreshNote.textContent = data.error || "The agent did not return a model list.";
      return;
    }
    const models = Array.isArray(data.models) ? data.models : [];
    let agent = agents.find((item) => item.ID === id || item.id === id);
    if (!agent) {
      agent = { id: id, models: models };
      agents.push(agent);
    }
    agent.Models = models;
    agent.models = models;
    fillModels();
    const count = models.length === 1 ? "1 model" : models.length + " models";
    const listed = [...modelSel.options].some((opt) => opt.value === previous);
    if (previous && listed) {
      modelSel.value = previous;
      refreshNote.textContent = count;
    } else if (previous && !modelSelectLabel.hidden) {
      const kept = document.createElement("option");
      kept.value = previous;
      kept.textContent = previous;
      kept.selected = true;
      modelSel.insertBefore(kept, modelSel.firstChild);
      refreshNote.textContent = count + ". The previous model is not in this catalog.";
    } else {
      refreshNote.textContent = count;
    }
  } catch {
    refreshNote.textContent = "The agent did not return a model list.";
  } finally {
    refreshButton.disabled = false;
  }
}

agentSel.addEventListener("change", fillModels);
refreshButton.addEventListener("click", refreshModels);
document.querySelectorAll("input[name=mode]").forEach((input) => input.addEventListener("change", applyMode));
fillModels();
applyMode();

const labelProviders = JSON.parse(form.dataset.labelProviders || "[]");
const labelProviderSel = document.getElementById("labels-provider");
const labelModelSel = document.getElementById("labels-model");
const labelKeyName = document.getElementById("labels-key-name");
const labelKeyInput = document.getElementById("labels-key");
const labelKeyHint = document.getElementById("labels-key-hint");

function fillLabelProvider() {
  if (!labelProviderSel || !labelModelSel) return;
  const id = labelProviderSel.value;
  const p = labelProviders.find((item) => item.id === id);
  if (!p) return;
  const currentModel = labelModelSel.value;
  labelModelSel.replaceChildren();
  for (const m of p.models || []) {
    const opt = document.createElement("option");
    opt.value = m.id;
    opt.textContent = m.name + " (" + m.id + ")";
    if (m.id === currentModel) opt.selected = true;
    labelModelSel.appendChild(opt);
  }
  if (labelKeyName) labelKeyName.textContent = p.name + " API key";
  if (labelKeyInput) {
    if (p.keyFromEnv) labelKeyInput.placeholder = "Set by " + p.envKey;
    else if (p.keySaved) labelKeyInput.placeholder = "Saved · leave blank to keep";
    else labelKeyInput.placeholder = "Needed for Jev";
  }
  if (labelKeyHint) {
    labelKeyHint.textContent = "Stored in " + p.keyFile + ", not in config.yml. With Jev on, redacted chat text is sent to " + p.name + ".";
  }
}

if (labelProviderSel) {
  labelProviderSel.addEventListener("change", fillLabelProvider);
  fillLabelProvider();
}
