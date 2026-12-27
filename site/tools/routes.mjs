function group(label, folder, pages) {
	return { label, items: pages.map((page) => `docs/${folder}/${page}`) };
}

export const sidebar = [
	'docs/quickstart',
	group('Conceptos', 'conceptos', ['motor', 'eventos', 'recuperacion', 'plazos']),
	group('Guías', 'guias', ['postgres', 'empresas', 'comprobantes', 'bajas', 'remision', 'ambientes', 'produccion', 'nucleo']),
	group('Referencia', 'referencia', ['configuracion', 'estados', 'errores', 'limites', 'licencia']),
];

export const routes = sidebar.flatMap((entry) => typeof entry === 'string' ? [entry] : entry.items);
