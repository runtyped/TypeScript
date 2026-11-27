package runtyped_test

import (
	"testing"
)

// TestAliasedTypeImport checks that a type imported under another name is
// resolved by the name its module exports it under, and that its __Ω is
// imported under that name too. Resolving by the local alias reflected the
// wrong type when the alias collided with another export
// (`import { User as Other }` emitted `import { __ΩOther }`), and made the
// type any when it collided with nothing.
func TestAliasedTypeImport(t *testing.T) {
	t.Parallel()

	const m = "export interface User { id: number }\nexport interface Other { name: string }\n"
	const mDTS = "export interface User { id: number }\nexport declare const __ΩUser: any[];\n" +
		"export interface Other { name: string }\nexport declare const __ΩOther: any[];\n"

	cases := []struct {
		name       string
		files      map[string]string
		importLine string // the __Ω import app.js must have
		local      string // the local __Ω binding the type references
	}{
		{
			name:       "AliasCollidesWithOtherExport",
			files:      map[string]string{"m.ts": m, "app.ts": "import { User as Other } from './m';\nexport type X = Other;\n"},
			importLine: `import { __ΩUser as __ΩOther } from './m';`,
			local:      "__ΩOther",
		},
		{
			name:       "AliasCollidesWithNothing",
			files:      map[string]string{"m.ts": m, "app.ts": "import { User as U } from './m';\nexport type X = U;\n"},
			importLine: `import { __ΩUser as __ΩU } from './m';`,
			local:      "__ΩU",
		},
		{
			name:       "AliasCollidesInDTS",
			files:      map[string]string{"m.d.ts": mDTS, "app.ts": "import { User as Other } from './m';\nexport type X = Other;\n"},
			importLine: `import { __ΩUser as __ΩOther } from './m';`,
			local:      "__ΩOther",
		},
		{
			name: "AliasOfReExportAlias",
			files: map[string]string{
				"m.ts":     m,
				"index.ts": "export { User as Person } from './m';\n",
				"app.ts":   "import { Person as Other } from './index';\nexport type X = Other;\n",
			},
			importLine: `import { __ΩPerson as __ΩOther } from './index';`,
			local:      "__ΩOther",
		},
		{
			name:       "DefaultImportOfDefaultInterface",
			files:      map[string]string{"m.ts": "export default interface User { id: number }\n", "app.ts": "import U from './m';\nexport type X = U;\n"},
			importLine: `import { __ΩUser as __ΩU } from './m';`,
			local:      "__ΩU",
		},
		{
			name:       "DefaultImportUnderDeclarationName",
			files:      map[string]string{"m.ts": "export default interface User { id: number }\n", "app.ts": "import User from './m';\nexport type X = User;\n"},
			importLine: `import { __ΩUser } from './m';`,
			local:      "__ΩUser",
		},
		{
			name: "DefaultImportOfExportedLocal",
			files: map[string]string{
				"m.ts":   "export interface User { id: number }\nexport default User;\n",
				"app.ts": "import U from './m';\nexport type X = U;\n",
			},
			importLine: `import { __ΩUser as __ΩU } from './m';`,
			local:      "__ΩU",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			appJS := compileFilesJS(t, c.files)["/app.js"]
			t.Logf("app.js:\n%s", appJS)
			assertContains(t, appJS, c.importLine)
			assertContains(t, appJS, "() => "+c.local)
		})
	}

	// The reflected type is the imported one: m.js defines __ΩUser from User's
	// members, and app.js never imports __ΩOther, which reflects Other.
	t.Run("ReflectsTheImportedType", func(t *testing.T) {
		t.Parallel()
		out := compileFilesJS(t, map[string]string{"m.ts": m, "app.ts": "import { User as Other } from './m';\nexport type X = Other;\n"})
		assertNotContains(t, out["/app.js"], `import { __ΩOther }`)
		assertContains(t, out["/m.js"], "const __ΩUser = [")
	})

	// A default-exported type whose declaration is not exported under its own
	// name has no __Ω binding the importer can name, so it is any rather than
	// an import of a binding that does not exist.
	t.Run("DefaultImportOfUnexportedLocal", func(t *testing.T) {
		t.Parallel()
		appJS := compileFilesJS(t, map[string]string{
			"m.ts":   "interface User { id: number }\nexport default User;\n",
			"app.ts": "import U from './m';\nexport type X = U;\n",
		})["/app.js"]
		t.Logf("app.js:\n%s", appJS)
		assertNotContains(t, appJS, "__ΩUser")
		assertNotContains(t, appJS, "__ΩU ")
		assertNotContains(t, appJS, "import {")
	})

	// `export *` does not re-export a default export.
	t.Run("DefaultImportThroughExportStar", func(t *testing.T) {
		t.Parallel()
		appJS := compileFilesJS(t, map[string]string{
			"m.ts":     "export default interface User { id: number }\n",
			"index.ts": "export * from './m';\n",
			"app.ts":   "import U from './index';\nexport type X = U;\n",
		})["/app.js"]
		t.Logf("app.js:\n%s", appJS)
		assertNotContains(t, appJS, "__ΩUser")
	})
}
