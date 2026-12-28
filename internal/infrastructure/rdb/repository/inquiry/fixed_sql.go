package inquiry

const findUserIDsWithInquiriesSQL = `
SELECT i.user_id
FROM inquiries AS i
WHERE i.user_id = ANY($1::UUID[])
UNION
SELECT im.author_subject_id
FROM inquiry_messages AS im
WHERE im.author_subject_id = ANY($1::UUID[])`
