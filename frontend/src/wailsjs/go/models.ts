export namespace main {

	export class desktopDataDirState {
	    Supported: boolean;
	    Preference: string;
	    ActiveDir: string;
	    ActiveFilesDir: string;
	    DefaultDir: string;
	    PendingRestart: boolean;
	    LegacyDirs: string[];
	    LegacyBytes: number;
	    CanClean: boolean;
	    Error: string;

	    static createFrom(source: any = {}) {
	        return new desktopDataDirState(source);
	    }

	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.Supported = source["Supported"];
	        this.Preference = source["Preference"];
	        this.ActiveDir = source["ActiveDir"];
	        this.ActiveFilesDir = source["ActiveFilesDir"];
	        this.DefaultDir = source["DefaultDir"];
	        this.PendingRestart = source["PendingRestart"];
	        this.LegacyDirs = source["LegacyDirs"];
	        this.LegacyBytes = source["LegacyBytes"];
	        this.CanClean = source["CanClean"];
	        this.Error = source["Error"];
	    }
	}

}
