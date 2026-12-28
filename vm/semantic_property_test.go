package vm

import (
	"strings"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestSemanticPropertyPair(t *testing.T) {
	for _, c := range []struct {
		name, a, b, check string
		lose              bool
	}{
		{"presence", "r=maphaskey(#0.m,3); #0.m[8]=r;", "#0.m[3]=9;", "#0.m[8]==1 && #0.m[3]==9", false},
		{"no-op-add", "#0.lst=setadd(#0.lst,2); #0.notmap=9;", "#0.lst=setadd(#0.lst,4);", "equal(#0.lst,{1,2,4}) && #0.notmap==9", false},
		{"no-op-remove", "#0.lst=setremove(#0.lst,3); #0.notmap=9;", "#0.lst=setadd(#0.lst,4);", "equal(#0.lst,{1,2,4}) && #0.notmap==9", false},
		{"no-op-add-flip", "#0.lst=setadd(#0.lst,2); #0.notmap=9;", "#0.lst=setremove(#0.lst,2);", "", true},
		{"no-op-remove-flip", "#0.lst=setremove(#0.lst,3); #0.notmap=9;", "#0.lst=setadd(#0.lst,3);", "", true},
		{"delete-then-put", "#0.m=mapdelete(#0.m,3); #0.m[4]=6;", "#0.m[9]=1;", "!maphaskey(#0.m,3) && #0.m[4]==6 && #0.m[9]==1", false},
		{"put-then-delete", "#0.m[4]=6; #0.m=mapdelete(#0.m,3);", "#0.m[9]=1;", "!maphaskey(#0.m,3) && #0.m[4]==6 && #0.m[9]==1", false},
		{"delete-replace", "#0.m=mapdelete(#0.m,3); #0.m[3]=6;", "#0.m[9]=1;", "#0.m[3]==6 && #0.m[9]==1", false},
		{"put-delete", "#0.m[3]=6; #0.m=mapdelete(#0.m,3);", "#0.m[9]=1;", "!maphaskey(#0.m,3) && #0.m[9]==1", false},
		{"put-delete-cancelled", "#0.m[8]=6; #0.m=mapdelete(#0.m,8); #0.notmap=9;", "#0.m[9]=1;", "!maphaskey(#0.m,8) && #0.m[9]==1 && #0.notmap==9", false},
		{"put-delete-cancelled-twice", "for i in [1..40] if (!maphaskey(#0.m,8)) #0.m[8]=i; endif #0.m=mapdelete(#0.m,8); endfor #0.notmap=9;", "#0.m[9]=1;", "!maphaskey(#0.m,8) && #0.m[9]==1 && #0.notmap==9", false},
		{"put-delete-cancelled-then-put", "#0.m[8]=6; #0.m=mapdelete(#0.m,8); #0.m[4]=7;", "#0.m[9]=1;", "!maphaskey(#0.m,8) && #0.m[4]==7 && #0.m[9]==1", false},
		{"put-delete-cancelled-same-key", "#0.m[8]=6; #0.m=mapdelete(#0.m,8); #0.notmap=9;", "#0.m[8]=1;", "", true},
		{"delete-then-read", "#0.m=mapdelete(#0.m,3); #0.notmap=#0.m[#5];", "#0.m[9]=1;", "!maphaskey(#0.m,3) && #0.m[9]==1 && #0.notmap==2", false},
		{"delete-then-read-changed", "#0.m=mapdelete(#0.m,3); #0.notmap=#0.m[#5];", "#0.m[#5]=8;", "", true},
		{"delete-then-presence", "#0.m=mapdelete(#0.m,3); #0.notmap=maphaskey(#0.m,#5);", "#0.m[#5]=8;", "!maphaskey(#0.m,3) && #0.m[#5]==8 && #0.notmap==1", false},
		{"delete-then-presence-flip", "#0.m=mapdelete(#0.m,3); #0.notmap=maphaskey(#0.m,9);", "#0.m[9]=1;", "", true},
		{"delete-then-presence-own", "#0.m=mapdelete(#0.m,3); #0.notmap=maphaskey(#0.m,3);", "#0.m[9]=1;", "!maphaskey(#0.m,3) && #0.m[9]==1 && #0.notmap==0", false},
		{"delete-put-read-own", "#0.m=mapdelete(#0.m,3); #0.m[3]=6; #0.notmap=#0.m[3];", "#0.m[9]=1;", "#0.m[3]==6 && #0.m[9]==1 && #0.notmap==6", false},
		{"delete-put-read-other", "#0.m=mapdelete(#0.m,3); #0.m[4]=6; #0.notmap=#0.m[4]+#0.m[#5];", "#0.m[#5]=8;", "", true},
		{"delete-read-alias", "#0.m=mapdelete(#0.m,3); m=#0.m; a=m[#5]; b=m[\"a\"]; #0.notmap=a+b;", "#0.m[8]=1;", "!maphaskey(#0.m,3) && #0.m[8]==1 && #0.notmap==3", false},
		{"delete-read-put", "#0.m=mapdelete(#0.m,3); v=maphaskey(#0.m,#5) ? #0.m[#5] | 0; #0.m[#5]=v+1;", "#0.m[9]=1;", "!maphaskey(#0.m,3) && #0.m[#5]==3 && #0.m[9]==1", false},
		{"delete-read-put-changed", "#0.m=mapdelete(#0.m,3); v=maphaskey(#0.m,#5) ? #0.m[#5] | 0; #0.m[#5]=v+1;", "#0.m[#5]=8;", "", true},
		{"delete-read-cancelled", "#0.m[8]=6; #0.m=mapdelete(#0.m,8); #0.m[8]=7; a=#0.m[8]; #0.m=mapdelete(#0.m,8); #0.notmap=a;", "#0.m[9]=1;", "!maphaskey(#0.m,8) && #0.m[9]==1 && #0.notmap==7", false},
		{"delete-then-length", "#0.m=mapdelete(#0.m,3); a=#0.m[#5]; #0.notmap=length(#0.m)+a;", "#0.m[9]=1;", "", true},
		{"nested-then-read-entry", "#0.empty[1][2]=6; #0.notmap=length(#0.empty[1]);", "#0.empty[1][3]=7;", "", true},
		{"delete-restore", "v=#0.m[3]; #0.m=mapdelete(#0.m,3); #0.m[3]=v; #0.notmap=9;", "#0.m[9]=1;", "#0.m[3]==4 && #0.m[9]==1 && #0.notmap==9", false},
		{"delete-restore-same-key", "#0.m=mapdelete(#0.m,3); #0.m[3]=4; #0.notmap=9;", "#0.m[3]=5;", "#0.m[3]==4 && #0.notmap==9", false},
		{"delete-list-restore", "#0.m=mapdelete(#0.m,{3,#5}); #0.m[3]=4; #0.m[#5]=2; #0.notmap=9;", "#0.m[#5]=8;", "#0.m[3]==4 && #0.m[#5]==2 && #0.notmap==9", false},
		{"put-delete-cancelled-then-length", "#0.m[8]=6; #0.m=mapdelete(#0.m,8); #0.notmap=length(#0.m)+1;", "#0.m[9]=1;", "", true},
		{"alias-branch", "if (1) m=#0.m; v=6; m[3]=v; #0.m=m; endif", "#0.m[8]=9;", "#0.m[3]==6 && #0.m[8]==9", false},
		{"alias-loop", "for i in [1..2] m=#0.m; m[i]=i+1; #0.m=m; endfor", "#0.m[8]=9;", "#0.m[1]==2 && #0.m[2]==3 && #0.m[8]==9", false},
		{"alias-loop-escape", "for i in [1..2] m=#0.m; m[i]=i+1; #0.m=m; endfor #0.notmap=length(m);", "#0.m[8]=9;", "", true},
		{"alias-condition-escape", "if (1) m=#0.m; m[3]=5; #0.m=m; endif #0.notmap=length(m);", "#0.m[8]=9;", "", true},
		{"compound", "x=2; flag=1; if (x in #0.lst && flag) #0.notmap=1; endif", "#0.lst={2,1};", "#0.notmap==1", false},
		{"compound-flip", "x=2; flag=1; if (x in #0.lst && flag) #0.notmap=1; endif", "#0.lst={1};", "", true},
		{"loop-compare", "while (3 <= #0.notmap) #0.notmap=#0.notmap-3; break; endwhile", "#0.notmap=4;", "#0.notmap==1", false},
		{"ternary", "#0.notmap=(0 < length(#0.lst) || 0) ? 1 | 2;", "#0.lst={1};", "#0.notmap==1", false},
		{"add-reverse", "#0.notmap=2+#0.notmap;", "#0.notmap=4;", "#0.notmap==6", false},
		{"waif-pair", "w=#0.self; w.data[1]=8; w.data[3]=10;", "w=#0.self; w.data[2]=9;", "#0.self.data[1]==8 && #0.self.data[2]==9 && #0.self.data[3]==10", false},
		{"waif-fields", "w=#0.self; w.data[1]=8; w.other[1]=10;", "w=#0.self; w.data[2]=9; w.other[2]=6;", "#0.self.data[1]==8 && #0.self.data[2]==9 && #0.self.other[1]==10 && #0.self.other[2]==6", false},
		{"waif-prior", "w=#0.self; w.count=1; w.data[1]=8;", "w=#0.self; w.data[2]=9;", "#0.self.count==1 && #0.self.data[1]==8 && #0.self.data[2]==9", false},
		{"waif-discard", "w=#0.self; w.data; w.other[1]=8;", "w=#0.self; w.data[2]=9;", "#0.self.other[1]==8 && #0.self.data[2]==9", false},
		{"waif-discard-then-read", "w=#0.self; w.data; w.other[1]=length(w.data);", "w=#0.self; w.data[2]=9;", "", true},
		{"waif-conflict", "w=#0.self; w.data[1]=8; w.other[1]=w.data[3];", "w=#0.self; w.data[3]=9;", "", true},
		{"waif-read-after", "w=#0.self; w.data[1]=8; w.other[1]=w.data[1]+1;", "w=#0.self; w.data[3]=9;", "#0.self.other[1]==9 && #0.self.data[3]==9", false},
		{"waif-two-deltas", "w=#0.self; w.count=w.count+1; w.count=w.count+2;", "w=#0.self; w.count=8;", "#0.self.count==11", false},
		{"waif-escape-one", "w=#0.self; w.data[1]=8; w.other[1]=1; #0.notmap=length(w.data);", "w=#0.self; w.data[2]=9;", "", true},
		{"waif-escape-other", "w=#0.self; w.data[1]=8; w.other[1]=1; #0.notmap=length(w.data);", "w=#0.self; w.other[2]=9;", "#0.self.data[1]==8 && #0.self.other[1]==1 && #0.self.other[2]==9 && #0.notmap==2", false},
		{"waif-same-key", "w=#0.self; w.data[1]=8; w.data[1]=w.data[1]+1;", "w=#0.self; w.data[3]=9;", "#0.self.data[1]==9 && #0.self.data[3]==9", false},
		{"waif-overlap", "w=#0.self; w.data[1]=8; w.data[3]=10;", "w=#0.self; w.data[3]=9;", "", true},
		{"nested-then-whole-entry", "#0.empty[1][2]=6; #0.empty[1]=[2->6];", "#0.empty[1][3]=7;", "", true},
		{"case", "r=maphaskey(#0.m,\"a\",1); #0.m[8]=r;", "#0.m[3]=9;", "#0.m[8]==1 && #0.m[3]==9", false},
		{"alias", "m=#0.m; m[3]=m[3]+1; #0.m=m;", "#0.m[8]=9;", "#0.m[3]==5 && #0.m[8]==9", false},
		{"alias-reads", "k=#5; m=#0.m; a=m[3]; b=m[k]; c=m[\"a\"]; #0.notmap=a+b+c;", "#0.m[9]=9;", "#0.notmap==7 && #0.m[9]==9", false},
		{"alias-reads-changed", "m=#0.m; a=m[3]; b=m[#5]; #0.notmap=a+b;", "#0.m[#5]=8;", "", true},
		{"alias-presence", "m=#0.m; a=maphaskey(m,\"a\",1); #0.notmap=a;", "#0.m[8]=9;", "#0.notmap==1", false},
		{"alias-key-rebound", "k=3; m=#0.m; k=#5; m[k]=4; #0.m=m;", "#0.m[#5]=8;", "", true},
		{"string-length", "if (1 == length(#0.notmap)) #0.lst={1}; endif", "#0.notmap=\"é\";", "equal(#0.lst,{1})", false},
		{"string-length-flip", "if (1 == length(#0.notmap)) #0.lst={1}; endif", "#0.notmap=\"éé\";", "", true},
		{"escape", "m=#0.m; n=length(m); #0.m[8]=n;", "#0.m[9]=1;", "", true},
		{"alias-key-escape", "m=#0.m; n=m[3]; #0.m[8]=mapkeys(m);", "#0.m[9]=1;", "", true},
		{"alias-value-escape", "m=#0.m; n=m[3]; #0.m[8]=9 in m;", "#0.m[9]=9;", "", true},
		{"alias-guard", "m=#0.m; if (maphaskey(m,10)) return m[10]; endif m[10]=3; #0.m=m;", "#0.m[9]=1;", "#0.m[9]==1 && #0.m[10]==3", false},
		{"alias-delete", "m=#0.m; m=mapdelete(m,3); #0.m=m;", "#0.m[9]=1;", "!maphaskey(#0.m,3) && #0.m[9]==1", false},
		{"read-after-presence", "a=maphaskey(#0.m,3); #0.notmap=#0.m[3];", "#0.m[3]=9;", "", true},
		{"float", "j=1.5; #0.notmap=#0.notmap+j;", "#0.notmap=1;", "", true},
		{"float-add", "j=1.5; #0.notmap=#0.notmap+j;", "j=0.25; #0.notmap=#0.notmap+j;", "#0.notmap==3.75", false},
		{"float-add-reverse", "j=1.5; #0.notmap=j+#0.notmap;", "#0.notmap=8.0;", "#0.notmap==9.5", false},
		{"float-add-twice", "j=1.5; k=0.5; #0.notmap=#0.notmap+j; #0.notmap=#0.notmap-k;", "#0.notmap=#0.notmap+0.25;", "#0.notmap==3.25", false},
		{"float-subtract", "j=0.5; #0.notmap=#0.notmap-j;", "#0.notmap=8.0;", "#0.notmap==7.5", false},
		{"float-add-order", "j=0.1; #0.notmap=#0.notmap+j;", "#0.notmap=#0.notmap+0.7;", "#0.notmap==(2.0+0.7)+0.1", false},
		{"float-add-overflow", "j=1.7e308; #0.notmap=#0.notmap+j;", "#0.notmap=1.7e308;", "", true},
		{"float-subtract-overflow", "j=1.7e308; #0.notmap=#0.notmap-j;", "#0.notmap=-1.7e308;", "", true},
		{"float-add-read-after", "j=1.5; #0.notmap=#0.notmap+j; if (#0.notmap>5.0) #0.lst={}; endif", "#0.notmap=4.0;", "", true},
		{"waif-float", "j=1.5; w=#0.self; w.level=w.level+j;", "w=#0.self; w.level=w.level+0.25;", "#0.self.level==1.75", false},
		{"wrapped", "#0.notmap=#0.notmap+1;", "#0.notmap=9223372036854775807;", "#0.notmap==(-9223372036854775807-1)", false},
		{"set-remove-case", "#0.lst=setremove(#0.lst,\"XYZ\");", "#0.lst={\"xyz\",1,\"XYZ\"};", "equal(#0.lst,{1,\"XYZ\"})", false},
		{"whole-first", "v=#0.lst; #0.lst=setadd(#0.lst,4);", "#0.lst={5};", "", true},
		{"predicate-after", "#0.notmap=#0.notmap+1; if (#0.notmap>5) #0.lst={}; endif", "#0.notmap=4;", "", true},
		{"same-key", "m=#0.m; m[3]=m[3]+1; #0.m=m;", "#0.m[3]=6;", "", true},
		{"delete-order", "#0.m=mapdelete(#0.m,{3,#5});", "#0.m=mapdelete(#0.m,#5);", "", true},
		{"case-sensitive", "r=maphaskey(#0.m,\"A\",1); #0.m[8]=r;", "#0.m=[\"A\" -> 1];", "", true},
		{"type-changed", "#0.notmap=#0.notmap+1;", "#0.notmap=1.5;", "", true},
		{"nested-resize", "#0.empty[1][2]=6;", "#0.empty[1]=1;", "", true},
		{"set-add-case", "#0.lst=setadd(#0.lst,\"XYZ\");", "#0.lst={\"xyz\"};", "equal(#0.lst,{\"xyz\"})", false},
		{"delete", " #0.m=mapdelete(#0.m,{3,#5});", "#0.m[9]=1;", "!maphaskey(#0.m,3) && !maphaskey(#0.m,#5) && #0.m[9]==1", false},
		{"alreadyDeleted", "#0.m=mapdelete(#0.m,3);", "#0.m=mapdelete(#0.m,3);", "", true},
		{"nested", "#0.empty[1][2]=#0.empty[1][2]+1;", "#0.empty[1][3]=8;", "#0.empty[1][2]==5 && #0.empty[1][3]==8", false},
		{"counter", "#0.notmap=#0.notmap+2;", "#0.notmap=#0.notmap-1;", "#0.notmap==6", false},
		{"truth", "if (#0.notmap) #0.lst={9}; endif", "#0.notmap=8;", "equal(#0.lst,{9})", false},
		{"truth-flip", "if (#0.notmap) #0.lst={9}; endif", "#0.notmap=0;", "", true},
		{"truth-type", "if (#0.notmap) #0.lst={9}; endif", "#0.notmap=\"x\";", "", true},
		{"truth-type-flip", "if (#0.notmap) #0.lst={9}; endif", "#0.notmap=#5;", "", true},
		{"truth-not", "#0.m[8]=!#0.notmap;", "#0.notmap=8;", "#0.m[8]==0", false},
		{"truth-not-not", "#0.m[8]=!!#0.notmap;", "#0.notmap=0;", "", true},
		{"truth-list", "if (!#0.lst) #0.notmap=9; endif #0.m[8]=1;", "#0.lst={@#0.lst,7};", "#0.notmap==5 && #0.m[8]==1", false},
		{"truth-list-flip", "if (!#0.lst) #0.notmap=9; endif #0.m[8]=1;", "#0.lst={};", "", true},
		{"truth-ternary", "#0.m[8]=#0.notmap ? 1 | 2;", "#0.notmap=8;", "#0.m[8]==1", false},
		{"truth-ternary-value", "#0.m[8]=#0.notmap ? #0.notmap | 2;", "#0.notmap=8;", "", true},
		{"truth-and", "if (#0.notmap && #0.lst) #0.m[8]=1; endif", "#0.notmap=8; #0.lst={7};", "#0.m[8]==1", false},
		{"truth-and-flip", "if (#0.notmap && #0.lst) #0.m[8]=1; endif", "#0.lst={};", "", true},
		{"truth-or-statement", "#0.notmap || (#0.notmap=1); #0.m[8]=1;", "#0.notmap=8;", "#0.notmap==8 && #0.m[8]==1", false},
		{"truth-or-statement-flip", "#0.notmap || (#0.notmap=1); #0.m[8]=1;", "#0.notmap=0;", "", true},
		{"truth-or-value", "#0.m[8]=#0.notmap || 1;", "#0.notmap=8;", "", true},
		{"truth-and-value", "#0.m[8]=#0.notmap && 1;", "#0.notmap=0;", "", true},
		{"truth-while", "i=0; while (#0.notmap && i<100) i=i+1; endwhile #0.m[8]=i;", "#0.notmap=8;", "#0.m[8]==100", false},
		{"truth-then-value", "if (#0.notmap) #0.m[8]=#0.notmap; endif", "#0.notmap=8;", "", true},
		{"truth-then-write", "if (#0.notmap) #0.notmap=0; endif", "#0.notmap=8;", "", true},
		{"truth-then-delta", "if (#0.notmap) #0.notmap=#0.notmap+1; endif", "#0.notmap=8;", "#0.notmap==9", false},
		{"truth-delta-truth", "if (#0.notmap) #0.notmap=#0.notmap-5; endif if (!#0.notmap) #0.m[8]=1; endif", "#0.notmap=8;", "", true},
		{"truth-assigned", "if (x=#0.notmap) #0.m[8]=1; endif", "#0.notmap=8;", "", true},
		{"compare-value", "#0.m[8]=#0.notmap > 3;", "#0.notmap=8;", "#0.m[8]==1", false},
		{"compare-value-flip", "#0.m[8]=#0.notmap > 3;", "#0.notmap=2;", "", true},
		{"compare-statement", "now=4; (now <= #0.notmap && now < 9) || raise(E_INVARG); #0.m[8]=1;", "#0.notmap=8;", "#0.m[8]==1", false},
		{"compare-local-changed", "k=3; #0.m[8]=#0.notmap > (k=6);", "#0.notmap=8;", "", true},
		{"waif-truth", "w=#0.self; if (w.data) w.other[1]=8; endif", "w=#0.self; w.data[2]=9;", "#0.self.other[1]==8", false},
		{"waif-truth-flip", "w=#0.self; if (w.data) w.other[1]=8; endif", "w=#0.self; w.data=[];", "", true},
		{"nested-miss", "#0.m[8]=`#0.empty[1][9] ! E_RANGE => 0';", "#0.empty[1][2]=8;", "#0.m[8]==0", false},
		{"nested-miss-row-removed", "#0.m[8]=`#0.empty[1][9] ! E_RANGE => 0';", "#0.empty=mapdelete(#0.empty,1);", "#0.m[8]==0", false},
		{"nested-miss-row-added", "#0.m[8]=`#0.empty[7][9] ! E_RANGE => 0';", "#0.empty[7]=[1 -> 1];", "#0.m[8]==0", false},
		{"nested-miss-added", "#0.m[8]=`#0.empty[7][9] ! E_RANGE => 0';", "#0.empty[7]=[9 -> 1];", "", true},
		{"nested-hit-row-removed", "#0.m[8]=`#0.empty[1][2] ! E_RANGE => 0';", "#0.empty=mapdelete(#0.empty,1);", "", true},
		{"nested-miss-row-type", "#0.m[8]=`#0.empty[7][9] ! E_RANGE => 0';", "#0.empty[7]=1;", "", true},
		{"nested-miss-then-set", "if (!`#0.empty[7][9] ! E_RANGE => 0') #0.empty[7]=[9 -> 1]; endif", "#0.empty[7]=[1 -> 1];", "equal(#0.empty[7],[9 -> 1])", false},
		{"waif-nested-miss-row-added", "w=#0.self; #0.m[8]=`w.data[9][9] ! E_RANGE => 0';", "w=#0.self; w.data[9]=[1 -> 1];", "#0.m[8]==0", false},
		{"waif-nested-miss-added", "w=#0.self; #0.m[8]=`w.data[9][9] ! E_RANGE => 0';", "w=#0.self; w.data[9]=[9 -> 1];", "", true},
		{"typeof", "#0.m[8]=typeof(#0.lst)==LIST;", "#0.lst={7};", "#0.m[8]==1", false},
		{"typeof-changed", "#0.m[8]=typeof(#0.lst)==LIST;", "#0.lst=1;", "", true},
		{"typeof-in", "if (typeof(#0.notmap) in {INT,FLOAT}) #0.m[8]=1; endif", "#0.notmap=8;", "#0.m[8]==1", false},
		{"typeof-in-changed", "if (typeof(#0.notmap) in {INT,FLOAT}) #0.m[8]=1; endif", "#0.notmap=8.0;", "", true},
		{"typeof-after-delta", "#0.notmap=#0.notmap+1; #0.m[8]=typeof(#0.notmap);", "#0.notmap=8;", "#0.notmap==9 && #0.m[8]==INT", false},
		{"typeof-then-value", "if (typeof(#0.lst)==LIST) #0.m[8]=#0.lst; endif", "#0.lst={7};", "", true},
		{"typeof-in-loop", "for i in [1..200] typeof(#0.lst)==LIST || raise(E_TYPE); endfor #0.m[8]=1;", "#0.lst={7};", "#0.m[8]==1", false},
		{"waif-typeof", "w=#0.self; #0.m[8]=typeof(w.count);", "w=#0.self; w.count=8;", "#0.m[8]==INT", false},
		{"waif-typeof-changed", "w=#0.self; #0.m[8]=typeof(w.count);", "w=#0.self; w.count=8.0;", "", true},
		{"index-miss", "#0.m[8]=`#0.m[77] ! E_RANGE => 0';", "#0.m[9]=1;", "#0.m[8]==0", false},
		{"index-miss-added", "#0.m[8]=`#0.m[77] ! E_RANGE => 0';", "#0.m[77]=1;", "", true},
		{"nested-set-other-row", "#0.empty[1][2]=6; #0.m[8]=maphaskey(#0.empty,3) ? #0.empty[3] | 0;", "#0.empty[5]=[1 -> 1];", "#0.empty[1][2]==6 && maphaskey(#0.empty,5) && #0.m[8]==0", false},
		{"nested-set-other-row-changed", "#0.empty[1][2]=6; #0.m[8]=maphaskey(#0.empty,3) ? #0.empty[3] | 0;", "#0.empty[3]=[1 -> 1];", "", true},
		{"nested-set-sibling-read", "#0.empty[1][2]=6; #0.m[8]=`#0.empty[1][7] ! E_RANGE => 0';", "#0.empty[1][3]=6;", "#0.empty[1][3]==6 && #0.empty[1][2]==6 && #0.m[8]==0", false},
		{"nested-set-sibling-read-changed", "#0.empty[1][2]=6; #0.m[8]=`#0.empty[1][7] ! E_RANGE => 0';", "#0.empty[1][7]=6;", "", true},
		{"nested-set-own-read", "#0.empty[1][2]=6; #0.m[8]=#0.empty[1][2];", "#0.empty[1][2]=9;", "#0.empty[1][2]==6 && #0.m[8]==6", false},
		{"nested-set-row-read", "#0.empty[1][2]=6; #0.m[8]=#0.empty[1];", "#0.empty[1][3]=9;", "", true},
		{"nested-set-presence", "#0.empty[1][2]=6; #0.m[8]=maphaskey(#0.empty,1);", "#0.empty[1][3]=9;", "#0.empty[1][3]==9 && #0.empty[1][2]==6 && #0.m[8]==1", false},
		{"nested-set-then-row-set", "#0.empty[1][2]=6; #0.empty[4]=[1 -> 1];", "#0.empty[1][3]=9;", "#0.empty[1][3]==9 && #0.empty[1][2]==6 && #0.empty[4][1]==1", false},
		{"waif-nested-set-other-row", "w=#0.self; w.other[1][2]=6; #0.m[8]=maphaskey(w.other,3) ? w.other[3] | 0;", "w=#0.self; w.other[5]=[1 -> 1];", "#0.self.other[1][2]==6 && maphaskey(#0.self.other,5) && #0.m[8]==0", false},
		{"waif-nested-set-other-row-changed", "w=#0.self; w.other[1][2]=6; #0.m[8]=maphaskey(w.other,3) ? w.other[3] | 0;", "w=#0.self; w.other[3]=[1 -> 1];", "", true},
		{"waif-nested-set-sibling-read", "w=#0.self; w.other[1][2]=6; #0.m[8]=`w.other[1][7] ! E_RANGE => 0';", "w=#0.self; w.other[1][3]=6;", "#0.self.other[1][3]==6 && #0.self.other[1][2]==6 && #0.m[8]==0", false},
		{"waif-nested-set-sibling-read-changed", "w=#0.self; w.other[1][2]=6; #0.m[8]=`w.other[1][7] ! E_RANGE => 0';", "w=#0.self; w.other[1][7]=6;", "", true},
		{"waif-nested-set-own-read", "w=#0.self; w.other[1][2]=6; #0.m[8]=w.other[1][2];", "w=#0.self; w.other[1][2]=9;", "#0.self.other[1][2]==6 && #0.m[8]==6", false},
		{"waif-nested-set-row-read", "w=#0.self; w.other[1][2]=6; #0.m[8]=w.other[1];", "w=#0.self; w.other[1][3]=9;", "", true},
		{"waif-nested-set-presence", "w=#0.self; w.other[1][2]=6; #0.m[8]=maphaskey(w.other,1);", "w=#0.self; w.other[1][3]=9;", "#0.self.other[1][3]==9 && #0.self.other[1][2]==6 && #0.m[8]==1", false},
		{"waif-nested-set-then-row-set", "w=#0.self; w.other[1][2]=6; w.other[4]=[1 -> 1];", "w=#0.self; w.other[1][3]=9;", "#0.self.other[1][3]==9 && #0.self.other[1][2]==6 && #0.self.other[4][1]==1", false},
		{"is-clear-value-change", "#0.m[8]=is_clear_property(#0,\"empty\");", "#0.empty[7]=1;", "#0.m[8]==0", false},
		{"info-value-change", "#0.m[8]=property_info(#0,\"empty\")[2];", "#0.empty=[];", "#0.m[8]==\"rw\"", false},
		{"info-changed", "#0.m[8]=property_info(#0,\"empty\")[2];", "set_property_info(#0,\"empty\",{#0,\"r\"});", "", true},
		{"is-clear-then-value", "if (!is_clear_property(#0,\"empty\")) #0.m[8]=length(#0.empty); endif", "#0.empty[7]=1;", "", true},
		{"is-clear-after-entry-write", "#0.empty[9]=1; #0.m[8]=is_clear_property(#0,\"empty\");", "#0.empty[7]=1;", "#0.empty[7]==1 && #0.empty[9]==1 && #0.m[8]==0", false},
		{"is-clear-after-entry-read", "#0.m[8]=#0.empty[1][2]+is_clear_property(#0,\"empty\");", "#0.empty[7]=1;", "#0.m[8]==4", false},
		{"info-missing-then-added", "#0.m[8]=`property_info(#0,\"later\") ! E_PROPNF => 0';", "add_property(#0,\"later\",1,{#0,\"r\"});", "", true},
		{"nested-set-undone-other-row", "#0.empty[1][2]=6; #0.empty[1][2]=4; #0.m[8]=1;", "#0.empty[5]=[1 -> 1];", "#0.empty[1][2]==4 && #0.empty[5][1]==1", false},
		{"nested-set-undone-same-row", "#0.empty[1][2]=6; #0.empty[1][2]=4; #0.m[8]=1;", "#0.empty[1][2]=9;", "", true},
		{"nested-set-undone-after-read", "#0.m[8]=`#0.empty[7][1] ! E_RANGE => 0'; #0.empty[1][2]=6; #0.empty[1][2]=4;", "#0.empty[7]=[1 -> 1];", "", true},
		{"waif-nested-set-undone-other-row", "w=#0.self; w.other[1][2]=6; w.other[1][2]=4; #0.m[8]=1;", "w=#0.self; w.other[5]=[1 -> 1];", "#0.self.other[1][2]==4 && #0.self.other[5][1]==1", false},
		{"waif-nested-set-undone-same-row", "w=#0.self; w.other[1][2]=6; w.other[1][2]=4; #0.m[8]=1;", "w=#0.self; w.other[1][2]=9;", "(#0.self.other[1][2] in {4, 9}) && #0.m[8]==1", false},
		{"bound", "if (#0.notmap>=3) #0.notmap=#0.notmap-3; endif", "#0.notmap=#0.notmap-1;", "#0.notmap==1", false},
		{"flip", "if (#0.notmap>=3) #0.notmap=#0.notmap-3; endif", "#0.notmap=2;", "", true},
		{"setadd", "#0.lst=setadd(#0.lst,3);", "#0.lst=setadd(#0.lst,4);", "equal(#0.lst,{1,2,4,3})", false},
		{"setremove", "#0.lst=setremove(#0.lst,2);", "#0.lst=setadd(#0.lst,4);", "equal(#0.lst,{1,4})", false},
		{"append", "#0.lst={@#0.lst,3,4};", "#0.lst={@#0.lst,5};", "equal(#0.lst,{1,2,5,3,4})", false},
		{"trim", "k=1; #0.lst=#0.lst[($ - k) + 1..$];", "#0.lst={@#0.lst,5};", "equal(#0.lst,{5})", false},
		{"trim-literal", "#0.lst=#0.lst[($ - 1) + 1..$];", "#0.lst={@#0.lst,5};", "equal(#0.lst,{5})", false},
		{"trim-zero", "k=0; #0.lst=#0.lst[($ - k) + 1..$];", "#0.lst={@#0.lst,5};", "equal(#0.lst,{})", false},
		{"trim-append", "k=2; #0.lst={@#0.lst,3}; if (length(#0.lst) > k) #0.lst=#0.lst[($ - k) + 1..$]; endif", "k=2; #0.lst={@#0.lst,4}; if (length(#0.lst) > k) #0.lst=#0.lst[($ - k) + 1..$]; endif", "equal(#0.lst,{4,3})", false},
		{"trim-append-many", "k=2; for i in [11..160] #0.lst={@#0.lst,i}; if (length(#0.lst) > k) #0.lst=#0.lst[($ - k) + 1..$]; endif endfor", "#0.lst={@#0.lst,9};", "equal(#0.lst,{159,160})", false},
		{"trim-append-many-flip", "k=2; for i in [11..160] #0.lst={@#0.lst,i}; if (length(#0.lst) > k) #0.lst=#0.lst[($ - k) + 1..$]; endif endfor", "#0.lst={};", "", true},
		{"append-many-short", "k=500; for i in [11..160] #0.lst={@#0.lst,i}; if (length(#0.lst) > k) #0.lst=#0.lst[($ - k) + 1..$]; endif endfor", "#0.lst={@#0.lst,9};", "length(#0.lst)==153 && #0.lst[3]==9 && #0.lst[4]==11 && #0.lst[$]==160", false},
		{"append-many-short-flip", "k=152; for i in [11..160] #0.lst={@#0.lst,i}; if (length(#0.lst) > k) #0.lst=#0.lst[($ - k) + 1..$]; endif endfor", "#0.lst={@#0.lst,9};", "", true},
		{"trim-append-multi", "k=2; for i in ({3,4,5,6}) #0.lst={@#0.lst,i}; if (length(#0.lst) > k) #0.lst=#0.lst[($ - k) + 1..$]; endif endfor", "#0.lst={@#0.lst,9};", "equal(#0.lst,{5,6})", false},
		{"trim-append-flip", "k=2; #0.lst={@#0.lst,3}; if (length(#0.lst) > k) #0.lst=#0.lst[($ - k) + 1..$]; endif", "#0.lst={};", "", true},
		{"trim-too-short", "k=1; #0.lst=#0.lst[($ - k) + 1..$];", "#0.lst={};", "", true},
		{"trim-negative", "k=-1; #0.lst=#0.lst[($ - k) + 1..$];", "#0.lst={@#0.lst,5};", "", true},
		{"trim-type-changed", "k=1; #0.lst=#0.lst[($ - k) + 1..$];", "#0.lst=\"abc\";", "", true},
		{"trim-read-after", "k=1; #0.lst=#0.lst[($ - k) + 1..$]; #0.notmap=length(#0.lst);", "#0.lst={@#0.lst,5};", "", true},
		{"trim-inner-end", "k=1; #0.lst=#0.lst[($ - k) + 1..$ - 1];", "#0.lst={@#0.lst,5};", "", true},
		{"trim-other-start", "k=1; #0.lst=#0.lst[($ - k) + 2..$];", "#0.lst={@#0.lst,5};", "", true},
		{"trim-other-slot", "k=1; #0.lst=#0.notlst[($ - k) + 1..$];", "#0.notlst={@#0.notlst,5};", "", true},
		{"waif-trim", "w=#0.self; k=1; w.items={@w.items,3}; if (length(w.items) > k) w.items=w.items[($ - k) + 1..$]; endif w.items={@w.items,4}; w.items=w.items[($ - k) + 1..$];", "w=#0.self; w.items={@w.items,2};", "equal(#0.self.items,{4})", true},
		{"waif-trim-one", "w=#0.self; k=1; w.items={@w.items,3}; w.items=w.items[($ - k) + 1..$];", "w=#0.self; w.items={@w.items,2};", "equal(#0.self.items,{3})", false},
		{"computed-append", "d=\"lst\"; #0.(d)={@#0.(d),3};", "#0.lst={@#0.lst,5};", "equal(#0.lst,{1,2,5,3})", false},
		{"computed-trim-append", "d=\"LST\"; k=2; #0.(d)={@#0.(d),3}; if (length(#0.(d)) > k) #0.(d)=#0.(d)[($ - k) + 1..$]; endif", "#0.lst={@#0.lst,4};", "equal(#0.lst,{4,3})", false},
		{"computed-counter", "d=\"notmap\"; #0.(d)=#0.(d)+1;", "#0.notmap=#0.notmap+2;", "#0.notmap==8", false},
		{"computed-flip", "d=\"lst\"; k=2; #0.(d)={@#0.(d),3}; if (length(#0.(d)) > k) #0.(d)=#0.(d)[($ - k) + 1..$]; endif", "#0.lst={};", "", true},
		{"computed-read-after", "d=\"lst\"; #0.(d)={@#0.(d),3}; #0.notmap=length(#0.(d));", "#0.lst={@#0.lst,5};", "", true},
		{"computed-name-rebound", "d=\"lst\"; #0.(d)={@#0.(d),(d=\"notmap\")};", "#0.lst={@#0.lst,5};", "equal(#0.lst,{1,2,5,\"notmap\"}) && #0.notmap==5", false},
		{"computed-other-name", "d=\"lst\"; e=\"self\"; #0.(e)={@#0.(d),3};", "#0.lst={@#0.lst,5};", "", true},
		{"computed-call-name", "#0.(tostr(\"ls\",\"t\"))={@#0.(tostr(\"ls\",\"t\")),3};", "#0.lst={@#0.lst,5};", "", true},
		{"computed-builtin", "d=\"name\"; if (#0.(d) == \"x\") #0.notmap=1; endif #0.lst={@#0.lst,3};", "#0.lst={@#0.lst,5};", "equal(#0.lst,{1,2,5,3})", false},
		{"waif-computed", "w=#0.self; d=\"items\"; w.(d)={@w.(d),3};", "w=#0.self; w.items={@w.items,2};", "equal(#0.self.items,{2,3})", false},
		{"after", "#0.lst={@#0.lst,3}; #0.notmap=length(#0.lst);", "#0.lst={@#0.lst,5};", "", true},
		{"result", "#0.notmap=(#0.notmap=#0.notmap+3);", "#0.notmap=6;", "", true},
		{"member", "if (2 in #0.lst) #0.notmap=1; endif", "#0.lst={2,1};", "#0.notmap==1", false},
		{"member-operand-changed", "x=2; if (x in (x=#0).lst) #0.notmap=1; endif", "#0.lst={1};", "", true},
		{"index", "#0.notmap=2 in #0.lst;", "#0.lst={2,1};", "", true},
		{"length", "if (length(#0.lst)>0) #0.notmap=1; endif", "#0.lst={2,1,3};", "#0.notmap==1", false},
		{"waif-map", "w=#0.self; w.data[1]=8;", "w=#0.self; w.data[2]=9;", "#0.self.data[1]==8 && #0.self.data[2]==9", false},
		{"waif-map-and-field", "w=#0.self; w.data[1]=8; w.count=7;", "w=#0.self; w.data[2]=9; w.items={6};", "#0.self.data[1]==8 && #0.self.data[2]==9 && #0.self.count==7 && equal(#0.self.items,{6})", false},
		{"waif-map-other-field", "w=#0.self; w.data[1]=w.count+1;", "w=#0.self; w.data[2]=9; w.count=7;", "", true},
		{"waif-map-ordinary-before", "w=#0.self; #0.notmap=length(w.data); w.data[1]=8;", "w=#0.self; w.data[2]=9;", "", true},
		{"waif-map-ordinary-after", "w=#0.self; w.data[1]=8; #0.notmap=length(w.data);", "w=#0.self; w.data[2]=9;", "", true},
		{"waif-map-disjoint-read", "w=#0.self; #0.notmap=w.data[1];", "w=#0.self; w.data[2]=9; w.count=7;", "#0.notmap==5 && #0.self.data[2]==9 && #0.self.count==7", false},
		{"waif-flush", "w=#0.self; w.data[1]=8;", "w=#0.self; w.data[2]=9;", "", true},
		{"waif-read", "w=#0.self; #0.notmap=w.data[1]+1;", "w=#0.self; w.data[1]=9;", "", true},
		{"waif-counter", "w=#0.self; w.count=w.count+1;", "w=#0.self; w.count=w.count+1;", "#0.self.count==2", false},
		{"waif-list", "w=#0.self; w.items={@w.items,3};", "w=#0.self; w.items=setadd(w.items,2);", "equal(#0.self.items,{2,3})", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := maphaskeyEquivalenceStore(t)
			if strings.HasPrefix(c.name, "float") {
				runOn(t, s, s.DirectTxn(), "#0.notmap=2.0;")
			}
			if c.name == "trim-other-slot" {
				if ec := s.DirectTxn().DefineProperty(0, "notlst", dbstore.NewProperty(types.NewList([]types.Value{types.NewInt(7), types.NewInt(8)}), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
					t.Fatal(ec)
				}
			}
			if c.name == "string-length" || c.name == "string-length-flip" {
				runOn(t, s, s.DirectTxn(), "#0.notmap=\"a\";")
			}
			if c.name == "set-remove-case" {
				runOn(t, s, s.DirectTxn(), "#0.lst={\"xyz\"};")
			}
			if len(c.name) >= 4 && c.name[:4] == "waif" {
				w := types.NewWaif(0, 0)
				tx := s.DirectTxn()
				for field, val := range map[string]types.Value{"data": types.NewMap([][2]types.Value{{types.NewInt(1), types.NewInt(5)}, {types.NewInt(3), types.NewInt(7)}}), "other": types.NewMap([][2]types.Value{{types.NewInt(1), types.NewMap([][2]types.Value{{types.NewInt(2), types.NewInt(4)}})}}), "count": types.NewInt(0), "level": types.NewFloat(0), "items": types.NewList(nil)} {
					if ec := tx.DefineProperty(0, ":"+field, dbstore.NewProperty(val, 0, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
						t.Fatal(ec)
					}
					if ec := tx.SetWaifProperty(w, field, val); ec != types.E_NONE {
						t.Fatal(ec)
					}
				}
				if ec := tx.SetPropertyValue(0, "self", w); ec != types.E_NONE {
					t.Fatal(ec)
				}
			}
			runOn(t, s, s.DirectTxn(), "#0.empty=[1 -> [2 -> 4]];")
			a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
			defer a.Release()
			defer b.Release()
			runOn(t, s, a, c.a)
			runOn(t, s, b, c.b)
			if ec := b.Commit(); ec != types.E_NONE {
				t.Fatal(ec)
			}
			commit := a.Commit
			if c.name == "waif-flush" {
				commit = a.FlushStagedToLive
			}
			if ec := commit(); c.lose {
				if ec == types.E_NONE || !a.ValidationFailed() {
					t.Fatalf("wanted validation failure, got %v", ec)
				}
				return
			} else if ec != types.E_NONE {
				t.Fatal(ec, a.Conflicts())
			}
			runOn(t, s, s.DirectTxn(), "if (!("+c.check+")) raise(E_INVARG); endif")
		})
	}
}

func TestSemanticPropertyRebasedNoOp(t *testing.T) {
	s := maphaskeyEquivalenceStore(t)
	a := s.BeginSnapshot(0)
	defer a.Release()
	runOn(t, s, a, "#0.lst=setadd(#0.lst,4);")
	runOn(t, s, s.DirectTxn(), "#0.lst={1,2,4};")
	reader := s.BeginSnapshot(0)
	defer reader.Release()
	runOn(t, s, reader, "#0.notmap=length(#0.lst);")
	if ec := a.Commit(); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := reader.Commit(); ec != types.E_NONE {
		t.Fatal("unchanged list invalidated reader", ec)
	}
}

func TestSemanticPropertyMixedQuota(t *testing.T) {
	for _, tc := range []struct {
		update      string
		assignFirst bool
	}{
		{"#0.m=mapdelete(#0.m,1); #0.m[2]=22;", false},
		{"#0.m[2]=22; #0.m=mapdelete(#0.m,1);", true},
	} {
		update := tc.update
		for _, margin := range []int{-1, 0} {
			s := maphaskeyEquivalenceStore(t)
			runOn(t, s, s.DirectTxn(), "#0.m=[1->11];")
			a := s.BeginSnapshot(0)
			defer a.Release()
			// An assignment before deletion must fit even its intermediate map.
			peak := types.NewMap([][2]types.Value{{types.NewInt(2), types.NewInt(22)}, {types.NewInt(3), types.NewInt(33)}})
			if tc.assignFirst {
				peak = peak.MapSet(types.NewInt(1), types.NewInt(11))
			}
			runOnThisWith(t, s, a, 0, update, func(ctx *task.Context) {
				ctx.ServerOptions = &task.PendingServerOptions{MaxMapValueBytes: types.ValueBytes(peak) + margin}
			})
			runOn(t, s, s.DirectTxn(), "#0.m[3]=33;")
			if ec := a.Commit(); margin < 0 {
				if ec != types.E_INVARG || !a.ValidationFailed() {
					t.Fatalf("oversize %q replay committed: %v", update, ec)
				}
			} else if ec != types.E_NONE {
				t.Fatalf("legal %q replay failed: %v", update, ec)
			}
		}
	}
}

func TestSemanticPropertyQuota(t *testing.T) {
	for _, margin := range []int{-1, 0, 1} {
		s := maphaskeyEquivalenceStore(t)
		a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
		defer a.Release()
		defer b.Release()
		items := types.NewList([]types.Value{types.NewInt(1), types.NewInt(2), types.NewInt(3), types.NewInt(4)})
		runOnThisWith(t, s, a, 0, "#0.lst=setadd(#0.lst,4);", func(ctx *task.Context) {
			ctx.ServerOptions = &task.PendingServerOptions{MaxListValueBytes: types.ValueBytes(items) + margin}
		})
		runOn(t, s, b, "#0.lst={@#0.lst,3};")
		if ec := b.Commit(); ec != types.E_NONE {
			t.Fatal(ec)
		}
		ec := a.Commit()
		if margin < 0 {
			if ec == types.E_NONE || !a.ValidationFailed() {
				t.Fatalf("over-limit rebase committed: %v", ec)
			}
		} else if ec != types.E_NONE {
			t.Fatalf("legal rebase failed: %v", ec)
		}
	}
}

func TestSemanticPropertyProtectedBuiltin(t *testing.T) {
	for name, code := range map[string]string{
		"setadd":    "#0.lst=setadd(#0.lst,4);",
		"mapdelete": "#0.m=mapdelete(#0.m,3);",
		"maphaskey": "#0.notmap=maphaskey(#0.m,3,1);",
	} {
		s := maphaskeyEquivalenceStore(t)
		setTestWizardFlag(s, testWizardProgrammer, true)
		a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
		defer a.Release()
		defer b.Release()
		runOnThisWith(t, s, a, 1, code, func(ctx *task.Context) {
			ctx.Programmer = testWizardProgrammer
			ctx.ThisObj = 1
			ctx.ServerOptions = &task.PendingServerOptions{ProtectedBuiltins: map[string]bool{name: true}}
		})
		runOn(t, s, b, "#0.lst={@#0.lst,3}; #0.m[7]=8;")
		if ec := b.Commit(); ec != types.E_NONE {
			t.Fatal(ec)
		}
		if ec := a.Commit(); ec == types.E_NONE || !a.ValidationFailed() {
			t.Fatalf("protected %s committed: %v", name, ec)
		}
	}
}

func TestSemanticPropertyPredicateBoundary(t *testing.T) {
	for _, n := range []string{"6", "1"} {
		s := maphaskeyEquivalenceStore(t)
		a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
		defer a.Release()
		defer b.Release()
		runOn(t, s, a, "if (#0.notmap>=3) #0.lst={}; endif")
		next, _, ec := a.CommitAndRenewCarryingReads()
		if ec != types.E_NONE {
			t.Fatal(ec)
		}
		defer next.Release()
		runOn(t, s, b, "#0.notmap="+n+";")
		if ec := b.Commit(); ec != types.E_NONE {
			t.Fatal(ec)
		}
		runOn(t, s, next, "#0.m[7]=9;")
		if ec := next.Commit(); (ec == types.E_NONE) != (n == "6") {
			t.Fatalf("n=%s commit %v", n, ec)
		}
	}
}

func TestSemanticPropertyErrors(t *testing.T) {
	for _, c := range []struct {
		src  string
		want types.ErrorCode
	}{
		{"#0.m=mapdelete(#0.m,99);", types.E_RANGE},
		{"#0.m=mapdelete(#0.m,{3,99});", types.E_RANGE},
		{"#0.m=mapdelete(#0.m,{3,3});", types.E_RANGE},
		{"#0.secret=mapdelete(#0.secret,3);", types.E_PERM},
		{"#0.notmap=setadd(#0.notmap,3);", types.E_TYPE},
		{"#0.lst={@#0.lst,99};", types.E_QUOTA},
	} {
		t.Run(c.src, func(t *testing.T) {
			s := maphaskeyEquivalenceStore(t)
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			r := BuildVMRegistry()
			p, ds := r.Compiler().CompileMOO([]string{c.src})
			if len(ds) > 0 {
				t.Fatal(ds)
			}
			ctx := task.NewContext()
			ctx.Programmer = 1
			ctx.StoreTxn = tx
			if c.want == types.E_QUOTA {
				ctx.ServerOptions = &task.PendingServerOptions{MaxListValueBytes: 1, MaxConcatCatchable: true}
			}
			if got := runCompiledBytecodeProgram(p, r, s, ctx); got.Error != c.want {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

// Use identical bytecode with and without the projection metadata. Reset
// collections to the same size on every iteration so queues stay bounded.
func BenchmarkSemanticPropertyPair(b *testing.B) {
	for _, c := range []struct{ name, first, second, reset string }{
		{"counter", "#0.notmap=#0.notmap+1;", "#0.notmap=#0.notmap+1;", ""},
		{"no-op", "#0.lst=setadd(#0.lst,4);", "#0.lst=setadd(#0.lst,2); #0.notmap=#0.notmap+1;", "#0.lst={1,2};"},
		{"mixed", "#0.m[8]=9;", "#0.m=mapdelete(#0.m,3); #0.m[4]=6;", "#0.m=[3 -> 4];"},
		{"branch", "#0.m[8]=9;", "if (1) m=#0.m; v=6; m[3]=v; #0.m=m; endif", "#0.m=[3 -> 4];"},
		{"compound", "#0.lst={2,1};", "if (2 in #0.lst && 1) #0.notmap=#0.notmap+1; endif", "#0.lst={1,2};"},
		{"escrow", "if (#0.notmap>=0) #0.notmap=#0.notmap+1; endif", "if (#0.notmap>=0) #0.notmap=#0.notmap+1; endif", ""},
		{"alias", "m=#0.m; m[3]=m[3]+1; #0.m=m;", "m=#0.m; m[#5]=m[#5]+1; #0.m=m;", ""},
		{"nested", "#0.empty[1][1]=4;", "#0.empty[1][2]=5;", "#0.empty=[1 -> []];"},
		{"delete", "#0.m=mapdelete(#0.m,1);", "#0.m=mapdelete(#0.m,2);", "#0.m=[1 -> 3,2 -> 4];"},
		{"setadd", "#0.lst=setadd(#0.lst,3);", "#0.lst=setadd(#0.lst,4);", "#0.lst={1,2};"},
		{"setremove", "#0.lst=setremove(#0.lst,1);", "#0.lst=setremove(#0.lst,2);", "#0.lst={1,2};"},
		{"append", "#0.lst={@#0.lst,3};", "#0.lst={@#0.lst,4};", "#0.lst={1,2};"},
		{"predicate", "#0.lst={@#0.lst,4};", "if (1 in #0.lst) #0.notmap=#0.notmap+1; endif", "#0.lst={1,2};"},
	} {
		for _, mode := range []string{"whole", "projected"} {
			b.Run(c.name+"/"+mode, func(b *testing.B) {
				r := BuildVMRegistry()
				s := maphaskeyEquivalenceStore(b)
				prepare := func(src string) func(*dbstore.StoreTxn) {
					p, ds := r.Compiler().CompileMOO([]string{src})
					if len(ds) > 0 {
						b.Fatal(ds)
					}
					if mode == "whole" {
						p.PropertyUses = nil
					}
					return func(tx *dbstore.StoreTxn) {
						ctx := task.NewContext()
						ctx.Programmer = 0
						ctx.StoreTxn = tx
						if res := runCompiledBytecodeProgram(p, r, s, ctx); res.Error != types.E_NONE {
							b.Fatal(src, res)
						}
					}
				}
				ops := [2]func(*dbstore.StoreTxn){prepare(c.first), prepare(c.second)}
				var reset func(*dbstore.StoreTxn)
				if c.reset != "" {
					reset = prepare(c.reset)
				}
				lost := 0
				for b.Loop() {
					if reset != nil {
						reset(s.DirectTxn())
					}
					for i, tx := range [2]*dbstore.StoreTxn{s.BeginSnapshot(0), s.BeginSnapshot(0)} {
						ops[i](tx)
						if ec := tx.Commit(); ec != types.E_NONE {
							if !tx.ValidationFailed() {
								b.Fatal(ec)
							}
							lost++
						}
						tx.Release()
					}
				}
				b.ReportMetric(float64(lost)/float64(b.N), "losses/pair")
			})
		}
	}
}
