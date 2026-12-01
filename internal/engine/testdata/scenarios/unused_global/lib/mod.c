#define STEM_MODULE(name, enc, senc) { name##_##senc##_create_env }

struct mod { int (*create)(void); };

const struct mod mods[] = {
	STEM_MODULE(irish, LATIN1, ISO),
};
