import { readFile, writeFile, access } from 'node:fs/promises';
import { parse } from 'parse5';

import { routes } from './routes.mjs';

const children = (node) => node.childNodes ?? [];
const attr = (node, name) => node.attrs?.find((item) => item.name === name)?.value;
const hasClass = (node, name) => attr(node, 'class')?.split(/\s+/).includes(name);
const plain = (node) => node.value ?? children(node).map(plain).join('');

function find(node, predicate) {
	if (predicate(node)) return node;
	for (const child of children(node)) {
		const match = find(child, predicate);
		if (match) return match;
	}
}

function fenced(code, language = '') {
	const fence = '`'.repeat(Math.max(2, ...[...code.matchAll(/`+/g)].map(([run]) => run.length)) + 1);
	return `\n\n${fence}${language}\n${code.trimEnd()}\n${fence}\n\n`;
}

function render(node, pageURL) {
	const tag = node.tagName;
	if (node.nodeName === '#text') return node.value.includes('\n') && !node.value.trim() ? '' : node.value.replace(/\s+/g, ' ');
	if (['script', 'style', 'svg', 'button', 'input', 'select', 'noscript'].includes(tag) ||
		attr(node, 'aria-hidden') === 'true' || attr(node, 'role') === 'tablist' ||
		['sr-only', 'sl-anchor-link', 'in-controls'].some((name) => hasClass(node, name))) return '';

	const inner = () => children(node).map((child) => render(child, pageURL)).join('').trim();
	if (/^h[1-6]$/.test(tag)) return `\n\n${'#'.repeat(Number(tag[1]))} ${inner()}\n\n`;
	switch (tag) {
		case 'p': return `\n\n${inner()}\n\n`;
		case 'br': return '  \n';
		case 'strong': case 'b': return `**${inner()}**`;
		case 'em': case 'i': return `*${inner()}*`;
		case 'code': {
			const content = plain(node);
			const delimiter = content.includes('`') ? '`` ' : '`';
			return delimiter + content + [...delimiter].reverse().join('');
		}
		case 'pre': {
			const code = find(node, (child) => child.tagName === 'code') ?? node;
			const lines = children(code).filter((child) => hasClass(child, 'ec-line'));
			const content = lines.length
				? lines.map((line) => plain(find(line, (child) => hasClass(child, 'code')) ?? line)).join('\n')
				: plain(code);
			return fenced(content, attr(node, 'data-language') ?? '');
		}
		case 'a': {
			const label = inner();
			const href = attr(node, 'href');
			if (!label || !href || label === 'Ver como Markdown') return '';
			return `[${label}](${new URL(href, pageURL).href})`;
		}
		case 'ul': case 'ol': {
			const items = children(node).filter((child) => child.tagName === 'li');
			return '\n\n' + items.map((item, index) => {
				const marker = tag === 'ul' ? '- ' : `${index + 1}. `;
				return marker + render(item, pageURL).trim().replaceAll('\n', '\n' + ' '.repeat(marker.length));
			}).join('\n') + '\n\n';
		}
		case 'table': {
			const rows = children(node).flatMap((group) => children(group)).filter((row) => row.tagName === 'tr');
			const cells = rows.map((row) => children(row).filter((cell) => ['td', 'th'].includes(cell.tagName))
				.map((cell) => render(cell, pageURL).trim().replaceAll('|', '\\|').replace(/\s*\n\s*/g, ' ')));
			if (!cells.length) return '';
			cells.splice(1, 0, cells[0].map(() => '---'));
			return '\n\n' + cells.map((row) => '| ' + row.join(' | ') + ' |').join('\n') + '\n\n';
		}
		case 'blockquote': return '\n\n' + inner().split('\n').map((line) => '> ' + line).join('\n') + '\n\n';
		case 'summary': case 'figcaption': case 'dt': {
			const label = inner();
			return label ? `\n\n**${label}**\n\n` : '';
		}
		case 'section': case 'article': case 'header': case 'figure': case 'details': case 'div':
			return '\n' + children(node).map((child) => render(child, pageURL)).join('') + '\n';
		case 'template': return node.content ? render(node.content, pageURL) : '';
		default: return children(node).map((child) => render(child, pageURL)).join('');
	}
}

export function markdownPages() {
	let config;
	return {
		name: 'intio-markdown',
		hooks: {
			'astro:config:done': ({ config: resolved }) => { config = resolved; },
			'astro:build:done': async ({ dir, pages, logger }) => {
				const site = new URL(config.base.replace(/\/$/, '') + '/', config.site);
				const exported = new Map();
				for (const { pathname } of pages) {
					const path = pathname.replace(/^\/|\/$/g, '');
					const html = path === '404' ? '404.html' : `${path ? path + '/' : ''}index.html`;
					const tree = parse(await readFile(new URL(html, dir), 'utf8'));
					const main = find(tree, (node) => node.tagName === 'main');
					if (!main || path === '404') continue;
					const content = find(main, (node) => hasClass(node, 'sl-markdown-content'));
					const title = find(main, (node) => node.tagName === 'h1');
					if (!content || !title) continue;
					const pageURL = new URL(path ? path + '/' : '', site);
					const hero = find(main, (node) => hasClass(node, 'in-hero-tagline'));
					const lead = hero ?? find(main, (node) => hasClass(node, 'in-lead'));
					const actions = find(main, (node) => hasClass(node, 'in-hero-actions'));
					const intro = lead ? plain(lead).trim() + '\n\n' : '';
					const links = hero && actions ? children(actions).map((action) => render(action, pageURL)).filter(Boolean).join(' · ') + '\n\n' : '';
					const body = render(content, pageURL)
						.split(/(^`{3,}[^\n]*\n[\s\S]*?^`{3,}$)/gm)
						.map((part, i) => i % 2 ? part : part.replace(/\n(?:[ \t]*\n){2,}/g, '\n\n'))
						.join('').trim();
					const output = path || 'index';
					await writeFile(new URL(output + '.md', dir), `# ${plain(title).trim()}\n\n${intro}${links}${body}\n`);
					exported.set(output, [plain(title).trim(), intro.trim()]);
				}
				const index = ['index', ...routes].map((path) => {
					if (!exported.has(path)) throw new Error(`Falta la versión Markdown de ${path}`);
					const [title, description] = exported.get(path);
					const url = new URL(path === 'index' ? '' : path + '/', site);
					return `- [${title}](${url}): ${description} [Markdown](${new URL(path + '.md', site)})`;
				}).join('\n');
				await writeFile(new URL('llms.txt', dir), `# Intio\n\n> Librería de Go para emitir comprobantes electrónicos peruanos ante SUNAT. Probada en el simulador y en beta. Sin uso en producción.\n\n## Documentación\n\n${index}\n`);
				await access(new URL('index.md', dir));
				logger.info(`Exportadas ${exported.size} páginas Markdown y llms.txt.`);
			},
		},
	};
}
