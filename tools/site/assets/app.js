const root = document.body.dataset.base;
const zh = document.documentElement.lang === "zh-CN";

for (const button of document.querySelectorAll("[data-copy]")) {
  const label = button.innerHTML;
  let timer;
  button.addEventListener("click", async () => {
    const box = button.closest(".terminal, .source");
    const code = box.querySelector(".panel:not([hidden]) code, .source pre code");
    try {
      await navigator.clipboard.writeText(code.textContent.trimEnd());
      button.textContent = zh ? "已复制" : "Copied";
    } catch {
      const range = document.createRange();
      range.selectNodeContents(code);
      window.getSelection().removeAllRanges();
      window.getSelection().addRange(range);
      button.textContent = zh ? "请手动复制" : "Select & copy";
    }
    clearTimeout(timer);
    timer = setTimeout(() => { button.innerHTML = label; }, 1800);
  });
}
for (const trigger of document.querySelectorAll("[data-demo]")) {
  trigger.addEventListener("click", () => {
    document.querySelectorAll("[data-demo]").forEach(b => b.setAttribute("aria-pressed", String(b === trigger)));
    document.querySelectorAll(".panel").forEach(el => { el.hidden = el.id !== trigger.dataset.demo; });
  });
}

const modal = document.querySelector("#search");
const input = modal.querySelector("input");
const results = modal.querySelector(".results");
let guides = [];
function renderResults() {
  const words = input.value.toLowerCase().trim().split(/\s+/);
  const hits = [];
  for (const item of guides) {
    const title = (item.label + " " + item.title).toLowerCase();
    const lead = item.desc.toLowerCase();
    const full = (title + " " + item.keywords).toLowerCase();
    if (!words.every(word => full.includes(word))) continue;
    const score = words.reduce((sum, word) =>
      sum + (title.includes(word) ? 3 : lead.includes(word) ? 1 : 0), 0);
    hits.push({ ...item, score });
  }
  hits.sort((a, b) => b.score - a.score);
  results.replaceChildren();
  for (const hit of hits) {
    const link = document.createElement("a");
    link.href = hit.url;
    const title = document.createElement("b");
    title.textContent = hit.title;
    const summary = document.createElement("small");
    summary.textContent = hit.desc;
    link.append(title, summary);
    results.append(link);
  }
  if (!hits.length) results.textContent = zh ? "未找到相关指南，请尝试其他关键词。" : "No results. Try a different term.";
}
async function openSearch() {
  if (modal.open) return;
  modal.showModal();
  input.value = "";
  input.focus();
  if (!guides.length) {
    try {
      const res = await fetch(root + "search.json");
      guides = (await res.json()).filter(g => g.lang === (zh ? "zh" : "en"));
    } catch {
      results.textContent = zh ? "索引加载失败，请重试。" : "Could not load the search index. Please retry.";
      return;
    }
  }
  renderResults();
}
input.addEventListener("input", renderResults);
modal.addEventListener("click", e => { if (e.target === modal) modal.close(); });
document.querySelector(".find").addEventListener("click", openSearch);
document.addEventListener("keydown", e => {
  if (modal.open) {
    const items = Array.from(results.querySelectorAll("a"));
    if (e.key === "Enter" && e.target === input) {
      e.preventDefault();
      items[0]?.click();
    }
    if (items.length && ["ArrowUp", "ArrowDown"].includes(e.key)) {
      e.preventDefault();
      const next = items.indexOf(e.target) + (e.key === "ArrowDown" ? 1 : -1);
      (items[next] || input).focus();
    }
  } else if (e.key === "/" || ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k")) {
    e.preventDefault();
    openSearch();
  }
});

const anchors = Array.from(document.querySelectorAll(".toc a[href^='#']"));
if (anchors.length) {
  const mark = () => {
    let current = anchors[0];
    for (const a of anchors) {
      if (document.getElementById(a.hash.slice(1)).getBoundingClientRect().top <= 125) current = a;
    }
    anchors.forEach(a => a.classList.toggle("current", a === current));
  };
  mark();
  window.addEventListener("scroll", mark, { passive: true });
}
