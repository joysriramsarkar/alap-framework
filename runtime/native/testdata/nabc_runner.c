/*
 * nabc_runner.c — host-side native runner for a documented subset of Alap
 * NABC v1 bytecode.
 *
 * This is a real decoder/executor, but deliberately a subset:
 *   - integer and string values, locals, arithmetic, comparisons
 *   - jumps/if/while, POP/DUP, PRINT/HALT/RETURN_VOID
 *
 * It does NOT implement functions/calls, arrays, maps, objects, floats,
 * channels, UI opcodes, or the Alap stdlib. It is not the canonical NilLang VM,
 * not a mobile runtime, and not proof that arbitrary Alap programs run natively.
 * Its purpose is to prove a native decoder/executor slice against the Go VM.
 *
 * Build: cc -O2 -std=c11 -o nabc_runner nabc_runner.c
 * Usage: nabc_runner file.nabc
 */
#include <errno.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

enum {
	OP_NOP = 0,
	OP_LOAD_CONST = 1,
	OP_LOAD_LOCAL = 2,
	OP_STORE_LOCAL = 3,
	OP_LOAD_GLOBAL = 4,
	OP_STORE_GLOBAL = 5,
	OP_LOAD_FIELD = 6,
	OP_STORE_FIELD = 7,
	OP_LOAD_INDEX = 8,
	OP_STORE_INDEX = 9,
	OP_POP = 10,
	OP_DUP = 11,
	OP_LOAD_NULL = 12,
	OP_LOAD_TRUE = 13,
	OP_LOAD_FALSE = 14,
	OP_LOAD_INT = 15,
	OP_LOAD_FLOAT = 16,
	OP_ADD = 17,
	OP_SUB = 18,
	OP_MUL = 19,
	OP_DIV = 20,
	OP_MOD = 21,
	OP_NEG = 22,
	OP_POW = 23,
	OP_NOT = 24,
	OP_AND = 25,
	OP_OR = 26,
	OP_EQ = 27,
	OP_NEQ = 28,
	OP_LT = 29,
	OP_GT = 30,
	OP_LTE = 31,
	OP_GTE = 32,
	OP_STR_CONCAT = 33,
	OP_JUMP = 34,
	OP_JUMP_IF_FALSE = 35,
	OP_JUMP_IF_TRUE = 36,
	OP_JUMP_IF_NOT_NULL = 37,
	OP_CALL = 38,
	OP_CALL_METHOD = 39,
	OP_RETURN = 40,
	OP_RETURN_VOID = 41,
	OP_NEW_OBJECT = 42,
	OP_NEW_ARRAY = 43,
	OP_NEW_MAP = 44,
	OP_NEW_CLASS = 45,
	OP_AWAIT = 46,
	OP_SPAWN_TASK = 47,
	OP_CHAN_SEND = 48,
	OP_CHAN_RECV = 49,
	OP_UI_CREATE = 50,
	OP_UI_PROP = 51,
	OP_UI_EVENT = 52,
	OP_UI_CHILD = 53,
	OP_UI_END = 54,
	OP_THROW = 55,
	OP_TRY_BEGIN = 56,
	OP_TRY_END = 57,
	OP_CATCH_BEGIN = 58,
	OP_PRINT = 59,
	OP_HALT = 60
};

enum { CONST_INT = 0, CONST_FLOAT = 1, CONST_STRING = 2, CONST_BOOL = 3, CONST_NULL = 4 };
enum { V_NULL, V_BOOL, V_INT, V_STRING };

typedef struct {
	uint8_t kind;
	int64_t integer;
	char *text;
} Constant;

typedef struct {
	uint8_t op;
	int32_t operand;
} Instruction;

typedef struct {
	char *name;
	uint32_t params;
	uint32_t locals;
	Constant *constants;
	uint32_t constant_count;
	Instruction *code;
	uint32_t code_count;
} Function;

typedef struct {
	char *name;
	Function *functions;
	uint32_t function_count;
} Module;

typedef struct {
	int kind;
	int64_t integer;
	char *text;
} Value;

static char *xstrdup(const char *s) {
	size_t n = strlen(s) + 1;
	char *out = malloc(n);
	if (!out) {
		fprintf(stderr, "nabc_runner: out of memory\n");
		exit(1);
	}
	memcpy(out, s, n);
	return out;
}

static void *xcalloc(size_t n, size_t size) {
	void *out = calloc(n, size);
	if (!out && n && size) {
		fprintf(stderr, "nabc_runner: out of memory\n");
		exit(1);
	}
	return out;
}

static int read_u32(const uint8_t *data, size_t size, size_t *off, uint32_t *out) {
	if (*off + 4 > size) return 0;
	*out = (uint32_t)data[*off] | ((uint32_t)data[*off + 1] << 8) |
	       ((uint32_t)data[*off + 2] << 16) | ((uint32_t)data[*off + 3] << 24);
	*off += 4;
	return 1;
}

static int read_u64(const uint8_t *data, size_t size, size_t *off, uint64_t *out) {
	if (*off + 8 > size) return 0;
	*out = 0;
	for (int i = 0; i < 8; i++) *out |= (uint64_t)data[*off + i] << (8 * i);
	*off += 8;
	return 1;
}

static int read_string(const uint8_t *data, size_t size, size_t *off, char **out) {
	uint32_t length;
	if (!read_u32(data, size, off, &length)) return 0;
	if (*off + length > size) return 0;
	if (length > (1u << 20)) return 0;
	char *s = xcalloc((size_t)length + 1, 1);
	memcpy(s, data + *off, length);
	*off += length;
	*out = s;
	return 1;
}

static void free_module(Module *module) {
	if (!module) return;
	for (uint32_t f = 0; f < module->function_count; f++) {
		Function *fn = &module->functions[f];
		free(fn->name);
		for (uint32_t c = 0; c < fn->constant_count; c++) free(fn->constants[c].text);
		free(fn->constants);
		free(fn->code);
	}
	free(module->functions);
	free(module->name);
}

static int parse_module(const uint8_t *data, size_t size, Module *module) {
	memset(module, 0, sizeof(*module));
	if (size < 8 || memcmp(data, "NABC", 4) != 0) {
		fprintf(stderr, "nabc_runner: missing NABC header\n");
		return 0;
	}
	size_t off = 4;
	uint32_t version;
	if (!read_u32(data, size, &off, &version)) return 0;
	if (version != 1) {
		fprintf(stderr, "nabc_runner: unsupported NABC version %u (want 1)\n", version);
		return 0;
	}
	if (!read_string(data, size, &off, &module->name)) return 0;
	if (!read_u32(data, size, &off, &module->function_count)) return 0;
	if (module->function_count > 4096) return 0;
	module->functions = xcalloc(module->function_count, sizeof(Function));
	for (uint32_t f = 0; f < module->function_count; f++) {
		Function *fn = &module->functions[f];
		if (!read_string(data, size, &off, &fn->name)) return 0;
		if (!read_u32(data, size, &off, &fn->params)) return 0;
		if (!read_u32(data, size, &off, &fn->locals)) return 0;
		if (!read_u32(data, size, &off, &fn->constant_count)) return 0;
		if (fn->constant_count > 65536) return 0;
		fn->constants = xcalloc(fn->constant_count, sizeof(Constant));
		for (uint32_t c = 0; c < fn->constant_count; c++) {
			if (off >= size) return 0;
			fn->constants[c].kind = data[off++];
			switch (fn->constants[c].kind) {
			case CONST_INT: {
				uint64_t v;
				if (!read_u64(data, size, &off, &v)) return 0;
				fn->constants[c].integer = (int64_t)v;
				break;
			}
			case CONST_STRING:
				if (!read_string(data, size, &off, &fn->constants[c].text)) return 0;
				break;
			case CONST_BOOL:
				if (off >= size) return 0;
				fn->constants[c].integer = data[off++] ? 1 : 0;
				break;
			case CONST_NULL:
				break;
			default:
				fprintf(stderr, "nabc_runner: unsupported constant kind %u\n", fn->constants[c].kind);
				return 0;
			}
		}
		if (!read_u32(data, size, &off, &fn->code_count)) return 0;
		if (fn->code_count > 1000000) return 0;
		fn->code = xcalloc(fn->code_count, sizeof(Instruction));
		for (uint32_t i = 0; i < fn->code_count; i++) {
			if (off + 5 > size) return 0;
			fn->code[i].op = data[off++];
			uint32_t operand;
			if (!read_u32(data, size, &off, &operand)) return 0;
			fn->code[i].operand = (int32_t)operand;
		}
	}
	return 1;
}

static Function *find_function(Module *module, const char *name) {
	for (uint32_t i = 0; i < module->function_count; i++)
		if (strcmp(module->functions[i].name, name) == 0) return &module->functions[i];
	return NULL;
}

typedef struct {
	Value stack[4096];
	size_t sp;
	Value *locals;
	uint32_t local_count;
} VM;

static void push(VM *vm, Value v) {
	if (vm->sp >= sizeof(vm->stack) / sizeof(vm->stack[0])) {
		fprintf(stderr, "nabc_runner: stack overflow\n");
		exit(1);
	}
	vm->stack[vm->sp++] = v;
}

static Value pop(VM *vm) {
	if (vm->sp == 0) {
		Value null_value = {V_NULL, 0, NULL};
		return null_value;
	}
	Value v = vm->stack[--vm->sp];
	return v;
}

static Value value_int(int64_t v) {
	Value out = {V_INT, v, NULL};
	return out;
}

static Value value_bool(int v) {
	Value out = {V_BOOL, v ? 1 : 0, NULL};
	return out;
}

static Value value_null(void) {
	Value out = {V_NULL, 0, NULL};
	return out;
}

static Value value_string(char *s) {
	Value out = {V_STRING, 0, s};
	return out;
}

static const char *value_text(Value v) {
	if (v.kind == V_STRING) return v.text ? v.text : "";
	return "";
}

static void print_value(Value v) {
	switch (v.kind) {
	case V_NULL: printf("nil"); break;
	case V_BOOL: printf("%s", v.integer ? "true" : "false"); break;
	case V_INT: printf("%lld", (long long)v.integer); break;
	case V_STRING: printf("%s", v.text ? v.text : ""); break;
	}
}

static int values_equal(Value a, Value b) {
	if (a.kind == V_STRING || b.kind == V_STRING)
		return strcmp(value_text(a), value_text(b)) == 0;
	return a.integer == b.integer;
}

static Value string_concat(Value a, Value b) {
	const char *as = value_text(a);
	const char *bs = value_text(b);
	size_t n = strlen(as) + strlen(bs) + 1;
	char *s = xcalloc(n, 1);
	strcat(s, as);
	strcat(s, bs);
	if (a.kind == V_STRING) free(a.text);
	if (b.kind == V_STRING) free(b.text);
	return value_string(s);
}

static int run_function(Function *fn) {
	VM vm;
	memset(&vm, 0, sizeof(vm));
	vm.local_count = fn->locals;
	vm.locals = xcalloc(fn->locals ? fn->locals : 1, sizeof(Value));
	for (uint32_t i = 0; i < fn->locals; i++) vm.locals[i] = value_null();

	size_t pc = 0;
	while (pc < fn->code_count) {
		Instruction ins = fn->code[pc];
		switch (ins.op) {
		case OP_NOP:
			pc++;
			break;
		case OP_LOAD_CONST: {
			if ((uint32_t)ins.operand >= fn->constant_count) goto bad_operand;
			Constant c = fn->constants[ins.operand];
			switch (c.kind) {
			case CONST_INT: push(&vm, value_int(c.integer)); break;
			case CONST_STRING: push(&vm, value_string(xstrdup(c.text ? c.text : ""))); break;
			case CONST_BOOL: push(&vm, value_bool((int)c.integer)); break;
			case CONST_NULL: push(&vm, value_null()); break;
			default: goto unsupported;
			}
			pc++;
			break;
		}
		case OP_LOAD_INT:
			push(&vm, value_int((int32_t)ins.operand));
			pc++;
			break;
		case OP_LOAD_NULL:
			push(&vm, value_null());
			pc++;
			break;
		case OP_LOAD_TRUE:
			push(&vm, value_bool(1));
			pc++;
			break;
		case OP_LOAD_FALSE:
			push(&vm, value_bool(0));
			pc++;
			break;
		case OP_LOAD_LOCAL:
			if ((uint32_t)ins.operand >= vm.local_count) goto bad_operand;
			push(&vm, vm.locals[ins.operand]);
			pc++;
			break;
		case OP_STORE_LOCAL:
			if ((uint32_t)ins.operand >= vm.local_count) goto bad_operand;
			vm.locals[ins.operand] = pop(&vm);
			pc++;
			break;
		case OP_POP:
			(void)pop(&vm);
			pc++;
			break;
		case OP_DUP: {
			Value v = pop(&vm);
			push(&vm, v);
			push(&vm, v);
			pc++;
			break;
		}
		case OP_ADD:
		case OP_SUB:
		case OP_MUL:
		case OP_DIV:
		case OP_MOD: {
			Value b = pop(&vm);
			Value a = pop(&vm);
			if (ins.op == OP_ADD && (a.kind == V_STRING || b.kind == V_STRING)) {
				push(&vm, string_concat(a, b));
				pc++;
				break;
			}
			if (a.kind != V_INT || b.kind != V_INT) {
				fprintf(stderr, "nabc_runner: arithmetic kinds a=%d b=%d values %lld %lld\n",
					a.kind, b.kind, (long long)a.integer, (long long)b.integer);
				goto type_error;
			}
			int64_t result = 0;
			if (ins.op == OP_ADD) result = a.integer + b.integer;
			if (ins.op == OP_SUB) result = a.integer - b.integer;
			if (ins.op == OP_MUL) result = a.integer * b.integer;
			if (ins.op == OP_DIV) {
				if (b.integer == 0) goto div_zero;
				result = a.integer / b.integer;
			}
			if (ins.op == OP_MOD) {
				if (b.integer == 0) goto div_zero;
				result = a.integer % b.integer;
			}
			push(&vm, value_int(result));
			pc++;
			break;
		}
		case OP_STR_CONCAT: {
			Value b = pop(&vm);
			Value a = pop(&vm);
			push(&vm, string_concat(a, b));
			pc++;
			break;
		}
		case OP_EQ:
		case OP_NEQ: {
			Value b = pop(&vm);
			Value a = pop(&vm);
			int equal = values_equal(a, b);
			push(&vm, value_bool(ins.op == OP_EQ ? equal : !equal));
			pc++;
			break;
		}
		case OP_LT:
		case OP_GT:
		case OP_LTE:
		case OP_GTE: {
			Value b = pop(&vm);
			Value a = pop(&vm);
			if (a.kind != V_INT || b.kind != V_INT) goto type_error;
			int result = 0;
			if (ins.op == OP_LT) result = a.integer < b.integer;
			if (ins.op == OP_GT) result = a.integer > b.integer;
			if (ins.op == OP_LTE) result = a.integer <= b.integer;
			if (ins.op == OP_GTE) result = a.integer >= b.integer;
			push(&vm, value_bool(result));
			pc++;
			break;
		}
		case OP_JUMP:
			pc = (size_t)(uint32_t)ins.operand;
			break;
		case OP_JUMP_IF_FALSE: {
			Value v = pop(&vm);
			if (v.kind == V_BOOL ? !v.integer : v.integer == 0)
				pc = (size_t)(uint32_t)ins.operand;
			else
				pc++;
			break;
		}
		case OP_JUMP_IF_TRUE: {
			Value v = pop(&vm);
			if (v.kind == V_BOOL ? v.integer : v.integer != 0)
				pc = (size_t)(uint32_t)ins.operand;
			else
				pc++;
			break;
		}
		case OP_PRINT: {
			int argc = ins.operand;
			if (argc < 0 || (size_t)argc > vm.sp) goto bad_operand;
			Value *parts = xcalloc((size_t)argc ? (size_t)argc : 1, sizeof(Value));
			for (int i = argc - 1; i >= 0; i--) parts[i] = pop(&vm);
			for (int i = 0; i < argc; i++) {
				if (i) putchar(' ');
				print_value(parts[i]);
			}
			putchar('\n');
			free(parts);
			pc++;
			break;
		}
		case OP_RETURN_VOID:
		case OP_HALT:
			free(vm.locals);
			return 0;
		default:
			goto unsupported;
		}
	}
	free(vm.locals);
	return 0;

unsupported:
	fprintf(stderr, "nabc_runner: unsupported opcode %u at %zu\n", fn->code[pc].op, pc);
	goto fail;
bad_operand:
	fprintf(stderr, "nabc_runner: invalid operand at %zu\n", pc);
	goto fail;
type_error:
	fprintf(stderr, "nabc_runner: type error at %zu (op=%u)\n", pc, fn->code[pc].op);
	goto fail;
div_zero:
	fprintf(stderr, "nabc_runner: division by zero at %zu\n", pc);
fail:
	free(vm.locals);
	return 1;
}

int main(int argc, char **argv) {
	if (argc != 2) {
		fprintf(stderr, "usage: %s file.nabc\n", argv[0]);
		return 2;
	}
	FILE *file = fopen(argv[1], "rb");
	if (!file) {
		fprintf(stderr, "nabc_runner: open %s: %s\n", argv[1], strerror(errno));
		return 1;
	}
	if (fseek(file, 0, SEEK_END) != 0) {
		fclose(file);
		return 1;
	}
	long length = ftell(file);
	if (length < 0 || length > (64L << 20)) {
		fclose(file);
		fprintf(stderr, "nabc_runner: invalid file size\n");
		return 1;
	}
	rewind(file);
	uint8_t *data = malloc((size_t)length);
	if (!data) {
		fclose(file);
		return 1;
	}
	if (fread(data, 1, (size_t)length, file) != (size_t)length) {
		free(data);
		fclose(file);
		return 1;
	}
	fclose(file);

	Module module;
	if (!parse_module(data, (size_t)length, &module)) {
		free(data);
		free_module(&module);
		return 1;
	}
	free(data);
	Function *main_fn = find_function(&module, "main");
	if (!main_fn) {
		fprintf(stderr, "nabc_runner: no main function\n");
		free_module(&module);
		return 1;
	}
	int rc = run_function(main_fn);
	free_module(&module);
	return rc;
}
