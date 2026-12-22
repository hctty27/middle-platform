<script setup lang="ts">
import { computed } from 'vue'

const props = defineProps<{ content: string }>()

function escapeHtml(raw: string): string {
  return raw
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;')
}

function inlineFormat(escapedLine: string): string {
  return escapedLine
    .replace(/`([^`]+)`/g, '<code class="aw-md-code">$1</code>')
    .replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>')
}

const safeHtml = computed(() => {
  const lines = escapeHtml(props.content || '').split(/\r?\n/)
  const out: string[] = []
  let i = 0
  while (i < lines.length) {
    const line = lines[i]
    const trimmed = line.trim()
    if (!trimmed) {
      i++
      continue
    }
    if (trimmed.startsWith('### ')) {
      out.push(`<h4>${inlineFormat(trimmed.slice(4))}</h4>`)
      i++
      continue
    }
    if (trimmed.startsWith('## ')) {
      out.push(`<h3>${inlineFormat(trimmed.slice(3))}</h3>`)
      i++
      continue
    }
    if (trimmed.startsWith('# ')) {
      out.push(`<h3>${inlineFormat(trimmed.slice(2))}</h3>`)
      i++
      continue
    }
    // Markdown table
    if (trimmed.startsWith('|') && i + 1 < lines.length && /^\|[\s:-]+\|/.test(lines[i + 1].trim())) {
      const headers = trimmed.split('|').slice(1, -1).map(s => inlineFormat(s.trim()))
      i += 2
      const bodyRows: string[] = []
      while (i < lines.length && lines[i].trim().startsWith('|')) {
        const cells = lines[i].trim().split('|').slice(1, -1).map(s => `<td>${inlineFormat(s.trim())}</td>`)
        bodyRows.push(`<tr>${cells.join('')}</tr>`)
        i++
      }
      out.push(`<div class="aw-md-table-wrap"><table class="aw-md-table"><thead><tr>${headers.map(h => `<th>${h}</th>`).join('')}</tr></thead><tbody>${bodyRows.join('')}</tbody></table></div>`)
      continue
    }
    // Bullet list
    if (/^[-*]\s+/.test(trimmed)) {
      const items: string[] = []
      while (i < lines.length && /^[-*]\s+/.test(lines[i].trim())) {
        items.push(`<li>${inlineFormat(lines[i].trim().replace(/^[-*]\s+/, ''))}</li>`)
        i++
      }
      out.push(`<ul>${items.join('')}</ul>`)
      continue
    }
    // Ordered list
    if (/^\d+\.\s+/.test(trimmed)) {
      const items: string[] = []
      while (i < lines.length && /^\d+\.\s+/.test(lines[i].trim())) {
        items.push(`<li>${inlineFormat(lines[i].trim().replace(/^\d+\.\s+/, ''))}</li>`)
        i++
      }
      out.push(`<ol>${items.join('')}</ol>`)
      continue
    }
    out.push(`<p>${inlineFormat(trimmed)}</p>`)
    i++
  }
  return out.join('')
})
</script>

<template>
  <div class="aw-md" v-html="safeHtml" />
</template>

<style scoped>
.aw-md {
  color: var(--aw-ink);
  font-size: 13px;
  line-height: 1.65;
  word-break: break-word;
}
.aw-md :deep(h3),
.aw-md :deep(h4) {
  margin: 10px 0 6px;
  font-size: 13.5px;
  font-weight: 600;
  color: var(--aw-ink);
}
.aw-md :deep(p) {
  margin: 0 0 8px;
}
.aw-md :deep(ul),
.aw-md :deep(ol) {
  margin: 4px 0 8px;
  padding-left: 20px;
}
.aw-md :deep(li) {
  margin-bottom: 3px;
}
.aw-md :deep(.aw-md-code) {
  font-family: var(--aw-font-mono);
  font-size: 12px;
  background: var(--aw-rail);
  padding: 1px 5px;
  border-radius: 3px;
  color: var(--aw-ink-2);
}
.aw-md :deep(.aw-md-table-wrap) {
  overflow-x: auto;
  margin: 8px 0;
}
.aw-md :deep(.aw-md-table) {
  width: 100%;
  border-collapse: collapse;
  font-size: 12px;
}
.aw-md :deep(.aw-md-table th),
.aw-md :deep(.aw-md-table td) {
  border: 1px solid var(--aw-line);
  padding: 5px 8px;
  text-align: left;
  font-variant-numeric: tabular-nums;
}
.aw-md :deep(.aw-md-table th) {
  background: var(--aw-canvas);
  font-weight: 600;
}
</style>
