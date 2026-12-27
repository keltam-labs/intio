// @ts-check
import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';
import starlightLinksValidator from 'starlight-links-validator';
import { markdownPages } from './tools/markdown-pages.mjs';
import { sidebar } from './tools/routes.mjs';

const base = '/intio';
export default defineConfig({
	site: 'https://docs.keltam.com',
	base,
	trailingSlash: 'always',
	integrations: [
		markdownPages(),
		starlight({
			title: 'Intio',
			description: 'Emite facturas, boletas y notas en Go directamente ante SUNAT.',
			logo: {
				light: './src/assets/intio-isotipo.svg',
				dark: './src/assets/intio-isotipo-oscuro.svg',
				alt: '',
			},
			favicon: '/favicon.svg',
			defaultLocale: 'root',
			locales: { root: { label: 'Español', lang: 'es' } },
			lastUpdated: false,
			customCss: [
				'@fontsource-variable/inter',
				'@fontsource-variable/jetbrains-mono',
				'./src/styles/theme.css',
			],
			components: {
				ThemeProvider: './src/components/overrides/ThemeProvider.astro',
				Hero: './src/components/overrides/Hero.astro',
				Sidebar: './src/components/overrides/Sidebar.astro',
				PageTitle: './src/components/overrides/PageTitle.astro',
			},
			head: [
				{ tag: 'meta', attrs: { name: 'theme-color', content: '#101719' } },
				{ tag: 'meta', attrs: { property: 'og:image', content: 'https://docs.keltam.com/intio/intio-social.png' } },
			],
			sidebar,
			plugins: [starlightLinksValidator()],
		}),
	],
});
