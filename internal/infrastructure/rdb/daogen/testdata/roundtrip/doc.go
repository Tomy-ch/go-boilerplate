// Package roundtrip は、daogen が生成した DAO で、実際の PostgreSQL に書いて読み直す試験です。
//
// 試験は、生成した model と query を import しますが、それらは commit しません。daogen の TestGeneratedDAO が、
// schema.sql の表から生成し、ビルドタグ daogen_roundtrip を付けてビルドします。タグが無いと、試験はビルドの対象になりません。
package roundtrip
