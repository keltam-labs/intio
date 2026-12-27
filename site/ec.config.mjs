// Bloques de código de Markdown y del componente Code.
import { defineEcConfig } from '@astrojs/starlight/expressive-code';
import { pluginLineNumbers } from '@expressive-code/plugin-line-numbers';
import {
	pluginCollapsibleSections,
	pluginCollapsibleSectionsTexts,
} from '@expressive-code/plugin-collapsible-sections';

pluginCollapsibleSectionsTexts.addLocale('es', {
	collapsedLines: '{lineCount} líneas ocultas',
});

export default defineEcConfig({
	themes: ['github-dark-default', 'github-light-default'],
	plugins: [pluginLineNumbers(), pluginCollapsibleSections()],
	defaultProps: {
		showLineNumbers: false,
		collapseStyle: 'collapsible-auto',
	},
	styleOverrides: {
		borderRadius: '0.75rem',
		borderColor: 'var(--in-border)',
		codeFontFamily: 'var(--__sl-font-mono)',
		codeFontSize: '0.875rem',
		codeLineHeight: '1.65',
		uiFontFamily: 'var(--__sl-font)',
		frames: {
			shadowColor: 'transparent',
			editorTabBarBackground: 'var(--in-code-chrome)',
			editorActiveTabIndicatorTopColor: 'var(--in-gold)',
			editorActiveTabIndicatorBottomColor: 'transparent',
			editorTabBarBorderBottomColor: 'var(--in-border)',
			terminalTitlebarBackground: 'var(--in-code-chrome)',
			terminalTitlebarBorderBottomColor: 'var(--in-border)',
		},
	},
});
