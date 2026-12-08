function stripInlineComment(line: string): string {
  let inSingle = false;
  let inDouble = false;
  for (let i = 0; i < line.length; i += 1) {
    const ch = line[i];
    if (ch === "\\" && inDouble) {
      i += 1;
      continue;
    }
    if (ch === "'" && !inDouble) {
      if (inSingle && line[i + 1] === "'") {
        i += 1;
        continue;
      }
      inSingle = !inSingle;
      continue;
    }
    if (ch === '"' && !inSingle) {
      inDouble = !inDouble;
      continue;
    }
    if (
      ch === "#" &&
      !inSingle &&
      !inDouble &&
      (i === 0 || /\s/.test(line[i - 1] ?? ""))
    ) {
      return line.slice(0, i).trimEnd();
    }
  }
  return line.trimEnd();
}

function splitTopLevel(input: string, sep: string): string[] {
  const parts: string[] = [];
  let depthBrace = 0;
  let depthBracket = 0;
  let inSingle = false;
  let inDouble = false;
  let start = 0;
  for (let i = 0; i < input.length; i += 1) {
    const ch = input[i];
    if (ch === "\\" && inDouble) {
      i += 1;
      continue;
    }
    if (ch === "'" && !inDouble) {
      if (inSingle && input[i + 1] === "'") {
        i += 1;
        continue;
      }
      inSingle = !inSingle;
      continue;
    }
    if (ch === '"' && !inSingle) {
      inDouble = !inDouble;
      continue;
    }
    if (inSingle || inDouble) continue;
    if (ch === "{") depthBrace += 1;
    else if (ch === "}") depthBrace = Math.max(0, depthBrace - 1);
    else if (ch === "[") depthBracket += 1;
    else if (ch === "]") depthBracket = Math.max(0, depthBracket - 1);
    else if (ch === sep && depthBrace === 0 && depthBracket === 0) {
      parts.push(input.slice(start, i));
      start = i + 1;
    }
  }
  parts.push(input.slice(start));
  return parts;
}

function findKeyColon(input: string): number {
  let depthBrace = 0;
  let depthBracket = 0;
  let inSingle = false;
  let inDouble = false;
  for (let i = 0; i < input.length; i += 1) {
    const ch = input[i];
    if (ch === "\\" && inDouble) {
      i += 1;
      continue;
    }
    if (ch === "'" && !inDouble) {
      if (inSingle && input[i + 1] === "'") {
        i += 1;
        continue;
      }
      inSingle = !inSingle;
      continue;
    }
    if (ch === '"' && !inSingle) {
      inDouble = !inDouble;
      continue;
    }
    if (inSingle || inDouble) continue;
    if (ch === "{") depthBrace += 1;
    else if (ch === "}") depthBrace = Math.max(0, depthBrace - 1);
    else if (ch === "[") depthBracket += 1;
    else if (ch === "]") depthBracket = Math.max(0, depthBracket - 1);
    else if (
      ch === ":" &&
      depthBrace === 0 &&
      depthBracket === 0 &&
      (i === input.length - 1 || /\s/.test(input[i + 1] ?? ""))
    ) {
      return i;
    }
  }
  return -1;
}

function parseScalar(raw: string): unknown {
  const s = raw.trim();
  if (!s || s === "null" || s === "~") return null;
  if (s === "true") return true;
  if (s === "false") return false;
  if (s.startsWith('"') && s.endsWith('"') && s.length >= 2) {
    try {
      return JSON.parse(s);
    } catch {
      return s.slice(1, -1);
    }
  }
  if (s.startsWith("'") && s.endsWith("'") && s.length >= 2) {
    return s.slice(1, -1).replace(/''/g, "'");
  }
  if (/^-?(?:0|[1-9]\d*)(?:\.\d+)?$/.test(s)) {
    const n = Number(s);
    if (Number.isFinite(n)) return n;
  }
  return s;
}

function mergeYamlInto(target: Record<string, unknown>, source: unknown) {
  for (const item of Array.isArray(source) ? source : [source]) {
    if (item && typeof item === "object" && !Array.isArray(item)) {
      for (const [mk, mv] of Object.entries(item as Record<string, unknown>)) {
        if (!Object.hasOwn(target, mk)) target[mk] = structuredClone(mv);
      }
    }
  }
}

function parseInlineValue(
  raw: string,
  anchors: Map<string, unknown> = new Map(),
): unknown {
  let s = raw.trim();
  let anchorName: string | null = null;
  const anchorMatch = /^&([A-Za-z0-9_-]+)\s+([\s\S]+)$/.exec(s);
  if (anchorMatch) {
    anchorName = anchorMatch[1]!;
    s = anchorMatch[2]!.trim();
  }
  const finish = (val: unknown): unknown => {
    if (anchorName && val !== undefined)
      anchors.set(anchorName, structuredClone(val));
    return val;
  };
  const aliasMatch = /^\*([A-Za-z0-9_-]+)$/.exec(s);
  if (aliasMatch) {
    return finish(
      anchors.has(aliasMatch[1]!)
        ? structuredClone(anchors.get(aliasMatch[1]!))
        : null,
    );
  }
  if (s.startsWith("{") && s.endsWith("}")) {
    const inner = s.slice(1, -1).trim();
    const obj: Record<string, unknown> = {};
    const merges: unknown[] = [];
    if (!inner) return finish(obj);
    for (const part of splitTopLevel(inner, ",")) {
      const trimmed = part.trim();
      if (!trimmed) continue;
      const idx = findKeyColon(trimmed);
      if (idx === -1) continue;
      const k = String(parseScalar(trimmed.slice(0, idx)) ?? "").trim();
      const v = parseInlineValue(trimmed.slice(idx + 1), anchors);
      if (k === "<<") merges.push(v);
      else if (k) obj[k] = v;
    }
    for (const m of merges) mergeYamlInto(obj, m);
    return finish(obj);
  }
  if (s.startsWith("[") && s.endsWith("]")) {
    const inner = s.slice(1, -1).trim();
    if (!inner) return finish([]);
    return finish(
      splitTopLevel(inner, ",")
        .map((p) => p.trim())
        .filter((p) => p.length > 0)
        .map((p) => parseInlineValue(p, anchors)),
    );
  }
  return finish(parseScalar(s));
}

type YamlLine = { indent: number; text: string };

function tokenizeYamlLines(raw: string): YamlLine[] {
  const clean = raw.replace(/^\uFEFF/, "").replace(/\r\n?/g, "\n");
  const rawLines = clean.split("\n");
  const out: YamlLine[] = [];
  for (let i = 0; i < rawLines.length; i += 1) {
    const stripped = stripInlineComment(rawLines[i] ?? "");
    const trimmed = stripped.trim();
    if (!trimmed || trimmed === "---" || trimmed === "...") continue;
    const indent = stripped.length - stripped.trimStart().length;
    let combined = trimmed;
    let openBraces = 0;
    let openBrackets = 0;
    const countDelims = (str: string) => {
      let inS = false;
      let inD = false;
      for (let j = 0; j < str.length; j += 1) {
        const c = str[j];
        if (c === "\\" && inD) {
          j += 1;
          continue;
        }
        if (c === "'" && !inD) inS = !inS;
        else if (c === '"' && !inS) inD = !inD;
        else if (!inS && !inD) {
          if (c === "{") openBraces += 1;
          else if (c === "}") openBraces -= 1;
          else if (c === "[") openBrackets += 1;
          else if (c === "]") openBrackets -= 1;
        }
      }
    };
    countDelims(combined);
    while ((openBraces > 0 || openBrackets > 0) && i + 1 < rawLines.length) {
      i += 1;
      const nextPart = stripInlineComment(rawLines[i] ?? "").trim();
      if (!nextPart) continue;
      combined += ` ${nextPart}`;
      countDelims(nextPart);
    }
    out.push({ indent, text: combined });
  }
  return out;
}

export function parseClashYaml(raw: string): unknown {
  const lines = tokenizeYamlLines(raw);
  if (lines.length === 0) return {};
  const anchors = new Map<string, unknown>();
  let index = 0;

  const isSeqText = (txt: string) => txt === "-" || txt.startsWith("- ");
  const isBlockScalarHeader = (txt: string) =>
    /^[|>][-+]?(?:\s*\d+)?$/.test(txt);

  function consumeBlockScalar(parentIndent: number, style: string): string {
    const collected: string[] = [];
    while (index < lines.length && lines[index]!.indent > parentIndent) {
      collected.push(lines[index]!.text);
      index += 1;
    }
    return style.startsWith(">") ? collected.join(" ") : collected.join("\n");
  }

  function parseBlock(minIndent: number): unknown {
    const first = lines[index];
    if (!first || first.indent < minIndent) return null;
    if (isSeqText(first.text)) {
      const arr: unknown[] = [];
      const seqIndent = first.indent;
      while (index < lines.length) {
        const cur = lines[index];
        if (!cur || cur.indent !== seqIndent || !isSeqText(cur.text)) break;
        let rest = cur.text.slice(1).trim();
        index += 1;
        let itemAnchor: string | null = null;
        const itemAnchorMatch = /^&([A-Za-z0-9_-]+)(?:\s+([\s\S]*))?$/.exec(
          rest,
        );
        if (itemAnchorMatch) {
          itemAnchor = itemAnchorMatch[1]!;
          rest = (itemAnchorMatch[2] ?? "").trim();
        }
        if (!rest) {
          const val = parseBlock(seqIndent + 1);
          if (itemAnchor && val !== undefined)
            anchors.set(itemAnchor, structuredClone(val));
          arr.push(val);
          continue;
        }
        if (
          (rest.startsWith("{") && rest.endsWith("}")) ||
          (rest.startsWith("[") && rest.endsWith("]")) ||
          rest.startsWith("*")
        ) {
          const val = parseInlineValue(rest, anchors);
          if (itemAnchor && val !== undefined)
            anchors.set(itemAnchor, structuredClone(val));
          arr.push(val);
          continue;
        }
        const colonIdx = findKeyColon(rest);
        if (colonIdx !== -1) {
          const itemObj: Record<string, unknown> = {};
          const merges: unknown[] = [];
          const k = String(parseScalar(rest.slice(0, colonIdx)) ?? "").trim();
          let vRaw = rest.slice(colonIdx + 1).trim();
          let propAnchor: string | null = null;
          const propAnchorMatch = /^&([A-Za-z0-9_-]+)(?:\s+([\s\S]*))?$/.exec(
            vRaw,
          );
          if (propAnchorMatch) {
            propAnchor = propAnchorMatch[1]!;
            vRaw = (propAnchorMatch[2] ?? "").trim();
          }
          let propVal: unknown;
          if (vRaw && isBlockScalarHeader(vRaw)) {
            propVal = consumeBlockScalar(seqIndent, vRaw);
          } else if (vRaw) {
            propVal = parseInlineValue(vRaw, anchors);
          } else {
            const child = lines[index];
            if (
              child &&
              (child.indent > seqIndent + 2 ||
                (child.indent > seqIndent && isSeqText(child.text)))
            ) {
              propVal = parseBlock(child.indent);
            } else {
              propVal = null;
            }
          }
          if (propAnchor && propVal !== undefined)
            anchors.set(propAnchor, structuredClone(propVal));
          if (k === "<<") merges.push(propVal);
          else if (k) itemObj[k] = propVal;

          const next = lines[index];
          if (next && next.indent > seqIndent && !isSeqText(next.text)) {
            const extra = parseBlock(next.indent);
            if (extra && typeof extra === "object" && !Array.isArray(extra)) {
              Object.assign(itemObj, extra);
            }
          }
          for (const m of merges) mergeYamlInto(itemObj, m);
          if (itemAnchor) anchors.set(itemAnchor, structuredClone(itemObj));
          arr.push(itemObj);
          continue;
        }
        const scalarVal = parseInlineValue(rest, anchors);
        if (itemAnchor && scalarVal !== undefined)
          anchors.set(itemAnchor, structuredClone(scalarVal));
        arr.push(scalarVal);
      }
      return arr;
    }

    const obj: Record<string, unknown> = {};
    const merges: unknown[] = [];
    const mapIndent = first.indent;
    while (index < lines.length) {
      const cur = lines[index];
      if (!cur || cur.indent < mapIndent) break;
      if (cur.indent > mapIndent) {
        index += 1;
        continue;
      }
      if (isSeqText(cur.text)) break;
      const colonIdx = findKeyColon(cur.text);
      if (colonIdx === -1) {
        index += 1;
        continue;
      }
      const k = String(parseScalar(cur.text.slice(0, colonIdx)) ?? "").trim();
      let vRaw = cur.text.slice(colonIdx + 1).trim();
      index += 1;
      let valAnchor: string | null = null;
      const valAnchorMatch = /^&([A-Za-z0-9_-]+)(?:\s+([\s\S]*))?$/.exec(vRaw);
      if (valAnchorMatch) {
        valAnchor = valAnchorMatch[1]!;
        vRaw = (valAnchorMatch[2] ?? "").trim();
      }
      let val: unknown;
      if (vRaw && isBlockScalarHeader(vRaw)) {
        val = consumeBlockScalar(mapIndent, vRaw);
      } else if (vRaw) {
        val = parseInlineValue(vRaw, anchors);
      } else {
        const next = lines[index];
        const isSameIndentSeq =
          next !== undefined &&
          next.indent === mapIndent &&
          isSeqText(next.text);
        if (
          !next ||
          next.indent < mapIndent ||
          (next.indent === mapIndent && !isSameIndentSeq)
        ) {
          val = null;
        } else {
          val = parseBlock(next.indent);
        }
      }
      if (valAnchor && val !== undefined)
        anchors.set(valAnchor, structuredClone(val));
      if (k === "<<") merges.push(val);
      else if (k) obj[k] = val;
    }
    for (const m of merges) mergeYamlInto(obj, m);
    return obj;
  }

  const first = lines[0];
  if (
    first &&
    (first.text.startsWith("{") || first.text.startsWith("[")) &&
    lines.length === 1
  ) {
    return parseInlineValue(first.text, anchors);
  }
  return parseBlock(0);
}

function yamlQuoteString(value: string): string {
  if (
    value.length > 0 &&
    !/[\x00-\x1f\x7f:#,{}\[\]&*!|>'"%@`?\\]/.test(value) &&
    value.trim() === value &&
    !["true", "false", "null", "~", "yes", "no", "on", "off"].includes(
      value.toLowerCase(),
    ) &&
    !/^-?(?:0|[1-9]\d*)(?:\.\d+)?$/.test(value) &&
    !value.startsWith("-")
  ) {
    return value;
  }
  return JSON.stringify(value);
}

function yamlKey(key: string): string {
  return /^[A-Za-z0-9_.-]+$/.test(key) ? key : JSON.stringify(key);
}

export function stringifyYaml(value: unknown, indent = 0): string {
  const pad = " ".repeat(indent);
  if (value === null || value === undefined) return "null";
  if (typeof value === "boolean" || typeof value === "number")
    return String(value);
  if (typeof value === "string") return yamlQuoteString(value);
  if (Array.isArray(value)) {
    if (value.length === 0) return "[]";
    return value
      .map((item) => {
        if (item === null || item === undefined || typeof item !== "object") {
          return `${pad}- ${stringifyYaml(item, 0)}`;
        }
        if (Array.isArray(item)) {
          return `${pad}-\n${stringifyYaml(item, indent + 2)}`;
        }
        const entries = Object.entries(item as Record<string, unknown>).filter(
          ([, v]) => v !== undefined,
        );
        if (entries.length === 0) return `${pad}- {}`;
        const [firstKey, firstVal] = entries[0]!;
        let head: string;
        if (firstVal !== null && typeof firstVal === "object") {
          const empty = Array.isArray(firstVal)
            ? firstVal.length === 0
            : Object.keys(firstVal as Record<string, unknown>).length === 0;
          head = empty
            ? `${pad}- ${yamlKey(firstKey)}: ${Array.isArray(firstVal) ? "[]" : "{}"}`
            : `${pad}- ${yamlKey(firstKey)}:\n${stringifyYaml(firstVal, indent + 4)}`;
        } else {
          head = `${pad}- ${yamlKey(firstKey)}: ${stringifyYaml(firstVal, 0)}`;
        }
        if (entries.length === 1) return head;
        const tail = entries
          .slice(1)
          .map(([k, v]) => {
            if (v !== null && typeof v === "object") {
              const empty = Array.isArray(v)
                ? v.length === 0
                : Object.keys(v as Record<string, unknown>).length === 0;
              return empty
                ? `${pad}  ${yamlKey(k)}: ${Array.isArray(v) ? "[]" : "{}"}`
                : `${pad}  ${yamlKey(k)}:\n${stringifyYaml(v, indent + 4)}`;
            }
            return `${pad}  ${yamlKey(k)}: ${stringifyYaml(v, 0)}`;
          })
          .join("\n");
        return `${head}\n${tail}`;
      })
      .join("\n");
  }
  const entries = Object.entries(value as Record<string, unknown>).filter(
    ([, v]) => v !== undefined,
  );
  if (entries.length === 0) return "{}";
  return entries
    .map(([k, v]) => {
      if (v !== null && typeof v === "object") {
        const empty = Array.isArray(v)
          ? v.length === 0
          : Object.keys(v as Record<string, unknown>).length === 0;
        return empty
          ? `${pad}${yamlKey(k)}: ${Array.isArray(v) ? "[]" : "{}"}`
          : `${pad}${yamlKey(k)}:\n${stringifyYaml(v, indent + 2)}`;
      }
      return `${pad}${yamlKey(k)}: ${stringifyYaml(v, 0)}`;
    })
    .join("\n");
}
