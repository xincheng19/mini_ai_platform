"use strict";

const form = document.querySelector("#submit-task");
const nodeList = document.querySelector("#nodes");
const taskList = document.querySelector("#tasks");
const taskCount = document.querySelector("#task-count");
const taskPlaceholder = document.querySelector("#task-placeholder");
const feedback = document.querySelector("#feedback");
const refreshButton = document.querySelector("#refresh");
const autoRefreshStatus = document.querySelector("#auto-refresh-status");
const autoRefreshLabel = autoRefreshStatus.textContent;
const submitButton = document.querySelector("#submit-button");
const nodeTemplate = document.querySelector("#node-template");
const nodeTaskTemplate = document.querySelector("#node-task-template");
const taskTemplate = document.querySelector("#task-template");

const statusLabels = {
  QUEUED: "等待中",
  RUNNING: "运行中",
  COMPLETED: "已完成",
  CANCELED: "已取消",
};
const actionLabels = { submit: "提交", complete: "完成", cancel: "取消" };
const timestamp = new Intl.DateTimeFormat("zh-CN", {
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hour12: false,
});
let renderedOverview;
let automaticRefresh;

async function request(path, payload, signal) {
  const options = payload === undefined ? { cache: "no-store", signal } : {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  };
  const response = await fetch(path, options);
  const data = await response.json();
  if (!response.ok) {
    throw new Error(data.error.message);
  }
  return data;
}

function renderNode(node, runningTasks) {
  const card = nodeTemplate.content.firstElementChild.cloneNode(true);
  card.querySelector(".node-id").textContent = node.id;
  card.querySelector(".node-total").textContent = `${node.totalGpu} 张 GPU`;
  card.querySelector(".node-used").textContent = `已分配 ${node.usedGpu}`;
  card.querySelector(".node-free").textContent = `剩余 ${node.freeGpu}`;

  const slots = card.querySelector(".gpu-slots");
  for (let index = 0; index < node.totalGpu; index++) {
    const slot = document.createElement("span");
    slot.classList.toggle("used", index < node.usedGpu);
    slots.append(slot);
  }

  const runningList = card.querySelector(".node-tasks");
  card.querySelector(".node-tasks-empty").hidden = runningTasks.length > 0;
  for (const task of runningTasks) {
    const item = nodeTaskTemplate.content.firstElementChild.cloneNode(true);
    item.querySelector(".node-task-name").textContent = task.name;
    item.querySelector(".node-task-id").textContent = task.id;
    item.querySelector(".node-task-gpu").textContent = `${task.gpuCount} 张 GPU`;
    runningList.append(item);
  }
  return card;
}

function renderTask(task) {
  const row = taskTemplate.content.firstElementChild.cloneNode(true);
  row.querySelector(".task-name").textContent = task.name;
  row.querySelector(".task-gpu").textContent = task.gpuCount;
  row.querySelector(".task-node").textContent = task.nodeId ?? "—";

  const status = row.querySelector(".task-status");
  status.classList.add(task.status.toLowerCase());
  status.textContent = statusLabels[task.status];

  const time = row.querySelector("time");
  time.dateTime = task.createdAt;
  time.textContent = timestamp.format(new Date(task.createdAt));

  const actions = row.querySelector(".task-actions");
  if (task.status === "QUEUED" || task.status === "RUNNING") {
    const availableActions = task.status === "RUNNING" ? ["complete", "cancel"] : ["cancel"];
    for (const action of availableActions) {
      const button = document.createElement("button");
      button.type = "button";
      button.className = `button secondary ${action}`;
      button.textContent = actionLabels[action];
      button.setAttribute("aria-label", `${actionLabels[action]} ${task.name}`);
      button.addEventListener("click", () => updateOverview(action, { id: task.id }));
      actions.append(button);
    }
  } else {
    actions.textContent = "—";
  }
  return row;
}

function renderOverview(overview) {
  if (autoRefreshStatus.textContent !== autoRefreshLabel) {
    autoRefreshStatus.textContent = autoRefreshLabel;
  }
  const snapshot = JSON.stringify(overview);
  if (snapshot === renderedOverview) {
    return;
  }

  const { tasks, nodes } = overview;
  const runningTasks = tasks.filter((task) => task.status === "RUNNING");
  const nodeCards = nodes.map((node) => {
    const assignedTasks = runningTasks.filter((task) => task.nodeId === node.id);
    return renderNode(node, assignedTasks);
  });
  nodeList.replaceChildren(...nodeCards);
  taskList.replaceChildren(...tasks.map(renderTask));
  taskCount.textContent = `共 ${tasks.length} 项`;
  taskCount.hidden = false;
  taskPlaceholder.textContent = "暂无任务。";
  taskPlaceholder.hidden = tasks.length > 0;
  renderedOverview = snapshot;
}

function showFeedback(message, tone = "") {
  feedback.className = tone ? `feedback ${tone}` : "feedback";
  feedback.textContent = message;
  feedback.hidden = message === "";
}

function setBusy(busy) {
  refreshButton.disabled = busy;
  submitButton.disabled = busy;
  for (const button of taskList.querySelectorAll("button")) {
    button.disabled = busy;
  }
}

async function updateOverview(action, payload) {
  automaticRefresh?.abort();
  setBusy(true);
  let successMessage = "";
  try {
    if (action) {
      const task = await request(`/api/tasks/${action}`, payload);
      if (action === "submit") {
        form.reset();
      }
      successMessage = task.status === "QUEUED"
        ? `「${task.name}」已提交，当前没有单个节点能满足 GPU 需求，任务正在排队。`
        : `「${task.name}」${statusLabels[task.status]}。`;
    }
    renderOverview(await request("/api/overview"));
    showFeedback(successMessage);
  } catch (error) {
    if (renderedOverview === undefined) {
      nodeList.querySelector(".placeholder").textContent = "节点用量暂不可用。";
      taskPlaceholder.textContent = "任务列表暂不可用。";
    }
    if (successMessage) {
      showFeedback(`${successMessage} 概览刷新失败，请手动刷新。${error.message}`, "warning");
    } else {
      const operation = action ? `${actionLabels[action]}任务失败` : "刷新概览失败";
      const hint = action === "submit" && error instanceof TypeError
        ? "。请先刷新列表核对是否已受理，再决定是否重试"
        : "";
      showFeedback(`${operation} · ${error.message}${hint}`, "error");
    }
  } finally {
    setBusy(false);
  }
}

async function refreshAutomatically() {
  if (refreshButton.disabled || automaticRefresh) {
    return;
  }
  const refresh = new AbortController();
  automaticRefresh = refresh;

  try {
    const overview = await request("/api/overview", undefined, refresh.signal);
    if (!refresh.signal.aborted) {
      renderOverview(overview);
    }
  } catch (error) {
    if (!refresh.signal.aborted) {
      autoRefreshStatus.textContent = `自动刷新失败 · ${error.message}`;
    }
  } finally {
    automaticRefresh = undefined;
  }
}

form.addEventListener("submit", (event) => {
  event.preventDefault();
  const fields = new FormData(form);
  updateOverview("submit", {
    name: fields.get("name"),
    gpuCount: Number(fields.get("gpuCount")),
  });
});

refreshButton.addEventListener("click", () => updateOverview());
updateOverview();
setInterval(refreshAutomatically, 5000);
